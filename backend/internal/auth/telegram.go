// Package auth valida o initData enviado pelos Telegram Mini Apps.
// Referência: https://core.telegram.org/bots/webapps#validating-data-received-via-the-mini-app
package auth

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

var (
	ErrMissingHash = errors.New("initData sem hash")
	ErrBadHash     = errors.New("assinatura do initData inválida")
	ErrExpired     = errors.New("initData expirado")
	ErrNoUser      = errors.New("initData sem usuário")
)

// User é o usuário do Telegram extraído do initData.
type User struct {
	ID           int64  `json:"id"`
	FirstName    string `json:"first_name"`
	LastName     string `json:"last_name,omitempty"`
	Username     string `json:"username,omitempty"`
	LanguageCode string `json:"language_code,omitempty"`
	PhotoURL     string `json:"photo_url,omitempty"`
}

// DisplayName retorna o nome a ser exibido nas salas e partidas.
func (u User) DisplayName() string {
	name := strings.TrimSpace(u.FirstName + " " + u.LastName)
	if name == "" && u.Username != "" {
		return "@" + u.Username
	}
	if name == "" {
		return "Jogador " + strconv.FormatInt(u.ID, 10)
	}
	return name
}

// AuthResult agrupa o usuário autenticado e metadados úteis do initData (ex.: start_param).
type AuthResult struct {
	User       User
	StartParam string
	QueryID    string
	AuthDate   time.Time
}

// ParseRoomStartParam extrai o código de sala de parâmetros no formato "room_<CODIGO>".
func ParseRoomStartParam(param string) (string, bool) {
	p := strings.TrimSpace(param)
	if len(p) <= len("room_") {
		return "", false
	}
	if !strings.EqualFold(p[:len("room_")], "room_") {
		return "", false
	}
	code := strings.ToUpper(strings.TrimSpace(p[len("room_"):]))
	if len(code) != 6 {
		return "", false
	}
	for _, r := range code {
		if (r < 'A' || r > 'Z') && (r < '0' || r > '9') {
			return "", false
		}
	}
	return code, true
}

// Validator valida initData com o token do bot.
type Validator struct {
	secretKey []byte
	maxAge    time.Duration
	now       func() time.Time
}

// NewValidator cria o validador. maxAge <= 0 desativa a checagem de expiração.
func NewValidator(botToken string, maxAge time.Duration) *Validator {
	mac := hmac.New(sha256.New, []byte("WebAppData"))
	mac.Write([]byte(botToken))
	return &Validator{secretKey: mac.Sum(nil), maxAge: maxAge, now: time.Now}
}

// Validate verifica a assinatura HMAC-SHA256 do initData e retorna o usuário.
func (v *Validator) Validate(initData string) (User, error) {
	res, err := v.ValidateWithMeta(initData)
	if err != nil {
		return User{}, err
	}
	return res.User, nil
}

// ValidateWithMeta verifica a assinatura HMAC-SHA256 do initData e retorna usuário + metadados.
func (v *Validator) ValidateWithMeta(initData string) (AuthResult, error) {
	values, err := url.ParseQuery(initData)
	if err != nil {
		return AuthResult{}, err
	}
	hash := values.Get("hash")
	if hash == "" {
		return AuthResult{}, ErrMissingHash
	}

	keys := make([]string, 0, len(values))
	for k := range values {
		if k == "hash" {
			continue
		}
		keys = append(keys, k)
	}
	sort.Strings(keys)
	pairs := make([]string, 0, len(keys))
	for _, k := range keys {
		pairs = append(pairs, k+"="+values.Get(k))
	}
	dataCheck := strings.Join(pairs, "\n")

	mac := hmac.New(sha256.New, v.secretKey)
	mac.Write([]byte(dataCheck))
	expected := mac.Sum(nil)
	got, err := hex.DecodeString(hash)
	if err != nil || !hmac.Equal(expected, got) {
		return AuthResult{}, ErrBadHash
	}

	var authDate time.Time
	if rawDate := values.Get("auth_date"); rawDate != "" {
		ts, err := strconv.ParseInt(rawDate, 10, 64)
		if err != nil {
			if v.maxAge > 0 {
				return AuthResult{}, ErrExpired
			}
		} else {
			authDate = time.Unix(ts, 0)
			if v.maxAge > 0 && v.now().Sub(authDate) > v.maxAge {
				return AuthResult{}, ErrExpired
			}
		}
	} else if v.maxAge > 0 {
		return AuthResult{}, ErrExpired
	}

	raw := values.Get("user")
	if raw == "" {
		return AuthResult{}, ErrNoUser
	}
	var u User
	if err := json.Unmarshal([]byte(raw), &u); err != nil || u.ID == 0 {
		return AuthResult{}, ErrNoUser
	}
	return AuthResult{
		User:       u,
		StartParam: values.Get("start_param"),
		QueryID:    values.Get("query_id"),
		AuthDate:   authDate,
	}, nil
}
