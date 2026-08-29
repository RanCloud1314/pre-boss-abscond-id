package httpapi

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/mail"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"
)

type claims struct {
	Sub      int64  `json:"sub"`
	Username string `json:"username"`
	Role     string `json:"role"`
	JTI      string `json:"jti"`
	Issued   int64  `json:"iat"`
	Expires  int64  `json:"exp"`
}

const (
	adminCookie    = "miniidc_admin"
	customerCookie = "miniidc_customer"
)

func (s *Server) register(w http.ResponseWriter, r *http.Request) {
	var in struct{ Username, Email, Password string }
	if !decode(w, r, &in) {
		return
	}
	in.Username, in.Email = strings.TrimSpace(in.Username), strings.ToLower(strings.TrimSpace(in.Email))
	if len(in.Username) < 3 || len(in.Username) > 40 {
		fail(w, 400, "用户名需为 3 到 40 个字符")
		return
	}
	if _, err := mail.ParseAddress(in.Email); err != nil {
		fail(w, 400, "邮箱格式不正确")
		return
	}
	if len(in.Password) < 8 || len(in.Password) > 72 {
		fail(w, 400, "密码需为 8 到 72 个字符")
		return
	}
	hash, _ := bcrypt.GenerateFromPassword([]byte(in.Password), bcrypt.DefaultCost)
	var id int64
	err := s.db.QueryRowContext(r.Context(), `INSERT INTO users(username,email,password_hash,role,status) VALUES($1,$2,$3,'customer','active') RETURNING id`, in.Username, in.Email, hash).Scan(&id)
	if err != nil {
		if strings.Contains(err.Error(), "unique") {
			fail(w, 409, "用户名或邮箱已存在")
		} else {
			databaseError(w, err)
		}
		return
	}
	token, err := s.issue(r.Context(), principal{ID: id, Username: in.Username, Role: "customer"})
	if err != nil {
		databaseError(w, err)
		return
	}
	s.setAuthCookie(w, r, customerCookie, token)
	reply(w, 201, map[string]any{"token": token, "user": map[string]any{"id": id, "username": in.Username, "role": "customer"}})
}

func (s *Server) adminLogin(w http.ResponseWriter, r *http.Request) {
	s.login(w, r, "admin", adminCookie)
}
func (s *Server) customerLogin(w http.ResponseWriter, r *http.Request) {
	s.login(w, r, "customer", customerCookie)
}

func (s *Server) login(w http.ResponseWriter, r *http.Request, role, cookieName string) {
	var in struct{ Account, Password string }
	if !decode(w, r, &in) {
		return
	}
	var p principal
	var hash, status string
	err := s.db.QueryRowContext(r.Context(), `SELECT id,username,role,password_hash,status FROM users WHERE role=$2 AND (lower(username)=lower($1) OR lower(email)=lower($1))`, strings.TrimSpace(in.Account), role).Scan(&p.ID, &p.Username, &p.Role, &hash, &status)
	if err != nil || status != "active" || bcrypt.CompareHashAndPassword([]byte(hash), []byte(in.Password)) != nil {
		fail(w, 401, "账号或密码错误")
		return
	}
	token, err := s.issue(r.Context(), p)
	if err != nil {
		databaseError(w, err)
		return
	}
	s.setAuthCookie(w, r, cookieName, token)
	reply(w, 200, map[string]any{"token": token, "user": p})
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	p := actor(r.Context())
	s.db.ExecContext(r.Context(), `DELETE FROM sessions WHERE jti=$1`, p.JTI)
	if p.Role == "admin" {
		s.clearAuthCookie(w, r, adminCookie)
	} else {
		s.clearAuthCookie(w, r, customerCookie)
	}
	reply(w, 200, map[string]bool{"ok": true})
}
func (s *Server) me(w http.ResponseWriter, r *http.Request) { reply(w, 200, actor(r.Context())) }

func (s *Server) issue(ctx context.Context, p principal) (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	now := time.Now()
	c := claims{Sub: p.ID, Username: p.Username, Role: p.Role, JTI: hex.EncodeToString(b), Issued: now.Unix(), Expires: now.Add(24 * time.Hour).Unix()}
	header := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"HS256","typ":"JWT"}`))
	payload, _ := json.Marshal(c)
	unsigned := header + "." + base64.RawURLEncoding.EncodeToString(payload)
	mac := hmac.New(sha256.New, s.jwtSecret)
	mac.Write([]byte(unsigned))
	token := unsigned + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	_, err := s.db.ExecContext(ctx, `INSERT INTO sessions(jti,user_id,expires_at) VALUES($1,$2,$3)`, c.JTI, c.Sub, time.Unix(c.Expires, 0))
	return token, err
}

func (s *Server) parseToken(token string) (claims, error) {
	var c claims
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return c, errors.New("bad token")
	}
	mac := hmac.New(sha256.New, s.jwtSecret)
	mac.Write([]byte(parts[0] + "." + parts[1]))
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil || !hmac.Equal(sig, mac.Sum(nil)) {
		return c, errors.New("bad signature")
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return c, err
	}
	if err = json.Unmarshal(payload, &c); err != nil || c.Expires < time.Now().Unix() {
		return c, errors.New("expired token")
	}
	return c, nil
}

func (s *Server) require(role string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth := bearerToken(r.Header.Get("Authorization"))
		if auth == "" {
			name := customerCookie
			if role == "admin" {
				name = adminCookie
			}
			cookie, err := r.Cookie(name)
			if err != nil {
				fail(w, 401, "请先登录")
				return
			}
			auth = cookie.Value
		}
		c, err := s.parseToken(auth)
		if err != nil {
			fail(w, 401, "登录已失效")
			return
		}
		var active bool
		err = s.db.QueryRowContext(r.Context(), `SELECT EXISTS(SELECT 1 FROM sessions s JOIN users u ON u.id=s.user_id WHERE s.jti=$1 AND s.expires_at>CURRENT_TIMESTAMP AND u.status='active')`, c.JTI).Scan(&active)
		if err != nil || !active {
			fail(w, 401, "登录已失效")
			return
		}
		if role != "" && c.Role != role {
			fail(w, 403, "无权访问")
			return
		}
		p := principal{ID: c.Sub, Username: c.Username, Role: c.Role, JTI: c.JTI}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), principalKey, p)))
	})
}

func bearerToken(v string) string {
	if strings.HasPrefix(v, "Bearer ") {
		return strings.TrimPrefix(v, "Bearer ")
	}
	return ""
}

func (s *Server) setAuthCookie(w http.ResponseWriter, r *http.Request, name, token string) {
	http.SetCookie(w, &http.Cookie{Name: name, Value: token, Path: cookiePath(name), MaxAge: 86400, HttpOnly: true, Secure: r.TLS != nil, SameSite: http.SameSiteLaxMode})
}

func (s *Server) clearAuthCookie(w http.ResponseWriter, r *http.Request, name string) {
	http.SetCookie(w, &http.Cookie{Name: name, Value: "", Path: cookiePath(name), MaxAge: -1, HttpOnly: true, Secure: r.TLS != nil, SameSite: http.SameSiteLaxMode})
}

func cookiePath(name string) string {
	if name == adminCookie {
		return "/api/admin"
	}
	return "/api"
}
