package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"

	"damas-tma/internal/auth"
	"damas-tma/internal/checkers"
)

const (
	wsReadLimitBytes = 64 * 1024
	wsSendBufferSize = 128
	wsWriteTimeout   = 10 * time.Second
)

var errSinkClosed = errors.New("conexão websocket encerrada")

type codedError interface {
	ErrorCode() string
}

type wsSink struct {
	conn      *websocket.Conn
	cancel    context.CancelFunc
	sendCh    chan OutgoingMessage
	doneCh    chan struct{}
	closeOnce sync.Once
}

func newWSSink(conn *websocket.Conn, cancel context.CancelFunc) *wsSink {
	return &wsSink{
		conn:   conn,
		cancel: cancel,
		sendCh: make(chan OutgoingMessage, wsSendBufferSize),
		doneCh: make(chan struct{}),
	}
}

func (s *wsSink) Send(msg OutgoingMessage) error {
	select {
	case <-s.doneCh:
		return errSinkClosed
	default:
	}

	select {
	case s.sendCh <- msg:
		return nil
	case <-s.doneCh:
		return errSinkClosed
	default:
		s.Close("slow_consumer")
		return errors.New("buffer de envio websocket cheio")
	}
}

func (s *wsSink) Close(reason string) {
	s.closeOnce.Do(func() {
		close(s.doneCh)
		if s.cancel != nil {
			s.cancel()
		}
		if len(reason) > 120 {
			reason = reason[:120]
		}
		go func(r string) {
			_ = s.conn.Close(websocket.StatusNormalClosure, r)
		}(reason)
	})
}

func (s *wsSink) writeLoop(ctx context.Context) {
	defer s.Close("writer_stopped")
	for {
		select {
		case <-ctx.Done():
			return
		case <-s.doneCh:
			return
		case msg := <-s.sendCh:
			payload, err := json.Marshal(msg)
			if err != nil {
				continue
			}
			writeCtx, cancel := context.WithTimeout(ctx, wsWriteTimeout)
			err = s.conn.Write(writeCtx, websocket.MessageText, payload)
			cancel()
			if err != nil {
				return
			}
		}
	}
}

func (s *Server) handleWS(w http.ResponseWriter, r *http.Request) {
	user, startParam, err := s.authenticateWS(r)
	if err != nil {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}

	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		InsecureSkipVerify: true,
	})
	if err != nil {
		s.logger.Warn("falha no upgrade websocket", "user_id", user.ID, "err", err)
		return
	}
	conn.SetReadLimit(wsReadLimitBytes)

	connCtx, cancel := context.WithCancel(r.Context())
	sink := newWSSink(conn, cancel)

	var writerWG sync.WaitGroup
	writerWG.Add(1)
	go func() {
		defer writerWG.Done()
		sink.writeLoop(connCtx)
	}()

	defer func() {
		sink.Close("disconnected")
		if s.mgr != nil {
			s.mgr.HandleDisconnect(user.ID, sink)
		}
		writerWG.Wait()
	}()

	if s.mgr != nil {
		reconnected, recErr := s.mgr.Reconnect(connCtx, user, sink)
		if recErr != nil {
			s.sendError(sink, mapDomainErrorCode(recErr), recErr.Error())
		} else if !reconnected && startParam != "" {
			if code, ok := auth.ParseRoomStartParam(startParam); ok {
				if joinErr := s.mgr.JoinRoom(connCtx, user, sink, code); joinErr != nil {
					s.sendError(sink, mapDomainErrorCode(joinErr), joinErr.Error())
				}
			}
		}
	}

	for {
		_, raw, readErr := conn.Read(connCtx)
		if readErr != nil {
			return
		}
		s.dispatchMessage(connCtx, user, sink, raw)
	}
}

func (s *Server) authenticateWS(r *http.Request) (auth.User, string, error) {
	q := r.URL.Query()
	initData := strings.TrimSpace(q.Get("initData"))
	if initData == "" {
		initData = strings.TrimSpace(q.Get("init_data"))
	}
	if initData == "" {
		authHeader := strings.TrimSpace(r.Header.Get("Authorization"))
		if len(authHeader) > 4 && strings.EqualFold(authHeader[:4], "tma ") {
			initData = strings.TrimSpace(authHeader[4:])
		}
	}

	queryStartParam := strings.TrimSpace(q.Get("startapp"))
	if queryStartParam == "" {
		queryStartParam = strings.TrimSpace(q.Get("start_param"))
	}

	if initData != "" {
		if s.validator == nil {
			return auth.User{}, "", errors.New("validador não configurado")
		}
		res, err := s.validator.ValidateWithMeta(initData)
		if err != nil {
			return auth.User{}, "", err
		}
		startParam := strings.TrimSpace(res.StartParam)
		if startParam == "" {
			startParam = queryStartParam
		}
		return res.User, startParam, nil
	}

	if s.devMode {
		rawDev := strings.TrimSpace(q.Get("dev_user"))
		if rawDev == "" {
			rawDev = strings.TrimSpace(r.Header.Get("X-Dev-User"))
		}
		if rawDev != "" {
			id, err := strconv.ParseInt(rawDev, 10, 64)
			if err != nil || id <= 0 {
				return auth.User{}, "", errors.New("dev_user inválido")
			}
			firstName := strings.TrimSpace(q.Get("dev_name"))
			if firstName == "" {
				firstName = "Dev " + strconv.FormatInt(id, 10)
			}
			return auth.User{
				ID:        id,
				FirstName: firstName,
				Username:  strings.TrimSpace(q.Get("dev_username")),
			}, queryStartParam, nil
		}
	}

	return auth.User{}, "", errors.New("credenciais ausentes")
}

func (s *Server) dispatchMessage(ctx context.Context, user auth.User, sink ClientSink, raw []byte) {
	var in IncomingMessage
	if err := json.Unmarshal(raw, &in); err != nil {
		s.sendError(sink, "invalid_json", "envelope JSON inválido")
		return
	}
	if s.mgr == nil {
		s.sendError(sink, "server_unavailable", "gerenciador de salas indisponível")
		return
	}

	switch in.Type {
	case MsgCreateRoom:
		var req CreateRoomPayload
		if !decodeOptionalPayload(in.Payload, &req) {
			s.sendError(sink, "invalid_payload", "payload CREATE_ROOM inválido")
			return
		}
		if _, err := s.mgr.CreateRoom(ctx, user, sink, req); err != nil {
			s.sendError(sink, mapDomainErrorCode(err), err.Error())
		}

	case MsgJoinRoom:
		var req JoinRoomPayload
		if !decodeRequiredPayload(in.Payload, &req) {
			s.sendError(sink, "invalid_payload", "payload JOIN_ROOM inválido")
			return
		}
		if err := s.mgr.JoinRoom(ctx, user, sink, req.Code); err != nil {
			s.sendError(sink, mapDomainErrorCode(err), err.Error())
		}

	case MsgQuickMatch:
		var req QuickMatchPayload
		if !decodeOptionalPayload(in.Payload, &req) {
			s.sendError(sink, "invalid_payload", "payload QUICK_MATCH inválido")
			return
		}
		if err := s.mgr.QuickMatch(ctx, user, sink, req); err != nil {
			s.sendError(sink, mapDomainErrorCode(err), err.Error())
		}

	case MsgMakeMove:
		var req MakeMovePayload
		if !decodeRequiredPayload(in.Payload, &req) {
			s.sendError(sink, "invalid_payload", "payload MAKE_MOVE inválido")
			return
		}
		if err := s.mgr.HandleMove(ctx, user.ID, req); err != nil {
			s.sendError(sink, mapDomainErrorCode(err), err.Error())
		}

	case MsgSelectBuff:
		var req SelectBuffPayload
		if !decodeRequiredPayload(in.Payload, &req) {
			s.sendError(sink, "invalid_payload", "payload SELECT_BUFF inválido")
			return
		}
		if err := s.mgr.HandleSelectBuff(ctx, user.ID, req); err != nil {
			s.sendError(sink, mapDomainErrorCode(err), err.Error())
		}

	case MsgResign:
		var req ResignPayload
		if !decodeOptionalPayload(in.Payload, &req) {
			s.sendError(sink, "invalid_payload", "payload RESIGN inválido")
			return
		}
		if err := s.mgr.HandleResign(ctx, user.ID); err != nil {
			s.sendError(sink, mapDomainErrorCode(err), err.Error())
		}

	default:
		s.sendError(sink, "unknown_type", "tipo de mensagem desconhecido: "+string(in.Type))
	}
}

func decodeOptionalPayload(raw json.RawMessage, dst any) bool {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return true
	}
	return json.Unmarshal(raw, dst) == nil
}

func decodeRequiredPayload(raw json.RawMessage, dst any) bool {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return false
	}
	return json.Unmarshal(raw, dst) == nil
}

func (s *Server) sendError(sink ClientSink, code, message string) {
	_ = sink.Send(OutgoingMessage{
		Type: MsgError,
		Payload: ErrorPayload{
			Code:    code,
			Message: message,
		},
	})
}

func mapDomainErrorCode(err error) string {
	var ce codedError
	if errors.As(err, &ce) {
		return ce.ErrorCode()
	}
	switch {
	case errors.Is(err, checkers.ErrInvalidConfig):
		return "invalid_config"
	case errors.Is(err, checkers.ErrNotYourTurn):
		return "not_your_turn"
	case errors.Is(err, checkers.ErrGameOver):
		return "game_over"
	case errors.Is(err, checkers.ErrDraftPending):
		return "draft_pending"
	case errors.Is(err, checkers.ErrNoPendingDraft):
		return "no_pending_draft"
	case errors.Is(err, checkers.ErrInvalidMove):
		return "invalid_move"
	case errors.Is(err, checkers.ErrMandatoryCapture):
		return "mandatory_capture"
	case errors.Is(err, checkers.ErrMajorityCapture):
		return "majority_capture"
	case errors.Is(err, checkers.ErrInvalidBuff):
		return "invalid_buff"
	case errors.Is(err, checkers.ErrInvalidBuffTarget):
		return "invalid_buff_target"
	case errors.Is(err, checkers.ErrInvalidDraftID):
		return "invalid_draft_id"
	default:
		return "command_error"
	}
}
