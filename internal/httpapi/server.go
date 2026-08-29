package httpapi

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"strconv"
	"strings"

	"miniidc/internal/alipayverify"
	"miniidc/internal/idcsmart"
)

type Server struct {
	db        *sql.DB
	upstream  *idcsmart.Client
	verify    *alipayverify.Client
	jwtSecret []byte
	adminPath string
	web       http.FileSystem
	handler   http.Handler
}

const uploadDir = "data/uploads"

func New(db *sql.DB, upstream *idcsmart.Client, jwtSecret, adminPath string, web http.FileSystem) *Server {
	adminPath = strings.Trim(adminPath, "/")
	if adminPath == "" {
		adminPath = "admin"
	}
	s := &Server{db: db, upstream: upstream, verify: alipayverify.New(), jwtSecret: []byte(jwtSecret), adminPath: adminPath, web: web}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/site", s.siteInfo)
	mux.HandleFunc("POST /api/auth/register", s.register)
	mux.HandleFunc("POST /api/auth/login", s.customerLogin)
	mux.Handle("POST /api/auth/logout", s.require("customer", http.HandlerFunc(s.logout)))
	mux.Handle("GET /api/me", s.require("customer", http.HandlerFunc(s.me)))
	mux.HandleFunc("POST /api/admin/login", s.adminLogin)
	mux.Handle("POST /api/admin/logout", s.require("admin", http.HandlerFunc(s.logout)))
	mux.Handle("GET /api/admin/me", s.require("admin", http.HandlerFunc(s.me)))

	mux.Handle("GET /api/admin/dashboard", s.require("admin", http.HandlerFunc(s.dashboard)))
	mux.Handle("GET /api/admin/settings", s.require("admin", http.HandlerFunc(s.getSettings)))
	mux.Handle("PUT /api/admin/settings", s.require("admin", http.HandlerFunc(s.saveSettings)))
	mux.Handle("POST /api/admin/settings/test", s.require("admin", http.HandlerFunc(s.testSettings)))
	mux.Handle("POST /api/admin/settings/renew-qr", s.require("admin", http.HandlerFunc(s.uploadRenewQR)))
	mux.Handle("DELETE /api/admin/settings/renew-qr", s.require("admin", http.HandlerFunc(s.deleteRenewQR)))
	mux.Handle("POST /api/admin/settings/support-qr", s.require("admin", http.HandlerFunc(s.uploadSupportQR)))
	mux.Handle("DELETE /api/admin/settings/support-qr", s.require("admin", http.HandlerFunc(s.deleteSupportQR)))
	mux.Handle("POST /api/admin/settings/icon", s.require("admin", http.HandlerFunc(s.uploadIcon)))
	mux.Handle("DELETE /api/admin/settings/icon", s.require("admin", http.HandlerFunc(s.deleteIcon)))
	mux.Handle("GET /api/admin/customers", s.require("admin", http.HandlerFunc(s.listCustomers)))
	mux.Handle("POST /api/admin/customers", s.require("admin", http.HandlerFunc(s.createCustomer)))
	mux.Handle("PATCH /api/admin/customers/{id}", s.require("admin", http.HandlerFunc(s.updateCustomer)))
	mux.Handle("POST /api/admin/customers/{id}/password", s.require("admin", http.HandlerFunc(s.resetCustomerPassword)))
	mux.Handle("GET /api/admin/hosts", s.require("admin", http.HandlerFunc(s.listAdminHosts)))
	mux.Handle("POST /api/admin/hosts", s.require("admin", http.HandlerFunc(s.createHost)))
	mux.Handle("GET /api/admin/hosts/{id}", s.require("admin", http.HandlerFunc(s.getHost)))
	mux.Handle("PATCH /api/admin/hosts/{id}", s.require("admin", http.HandlerFunc(s.updateHost)))
	mux.Handle("DELETE /api/admin/hosts/{id}", s.require("admin", http.HandlerFunc(s.deleteHost)))
	mux.Handle("POST /api/admin/hosts/{id}/refresh", s.require("admin", http.HandlerFunc(s.refreshHost)))
	mux.Handle("GET /api/admin/hosts/{id}/status", s.require("admin", http.HandlerFunc(s.getPowerStatus)))
	mux.Handle("GET /api/admin/hosts/{id}/systems", s.require("admin", http.HandlerFunc(s.getSystems)))
	mux.Handle("POST /api/admin/hosts/{id}/actions", s.require("admin", http.HandlerFunc(s.execAction)))
	mux.Handle("POST /api/admin/hosts/refresh", s.require("admin", http.HandlerFunc(s.refreshAllHosts)))
	mux.Handle("GET /api/admin/logs", s.require("admin", http.HandlerFunc(s.listLogs)))
	mux.Handle("GET /api/admin/verify", s.require("admin", http.HandlerFunc(s.getVerifyConfig)))
	mux.Handle("PUT /api/admin/verify", s.require("admin", http.HandlerFunc(s.saveVerifyConfig)))
	mux.Handle("PATCH /api/admin/customers/{id}/verify", s.require("admin", http.HandlerFunc(s.setCustomerVerify)))

	mux.Handle("GET /api/hosts", s.require("customer", http.HandlerFunc(s.listMyHosts)))
	mux.Handle("GET /api/hosts/{id}", s.require("customer", http.HandlerFunc(s.getHost)))
	mux.Handle("GET /api/hosts/{id}/status", s.require("customer", http.HandlerFunc(s.getPowerStatus)))
	mux.Handle("GET /api/hosts/{id}/systems", s.require("customer", http.HandlerFunc(s.getSystems)))
	mux.Handle("POST /api/hosts/{id}/actions", s.require("customer", http.HandlerFunc(s.execAction)))
	mux.Handle("GET /api/verify/me", s.require("customer", http.HandlerFunc(s.myVerify)))
	mux.Handle("POST /api/verify/init", s.require("customer", http.HandlerFunc(s.initVerify)))
	mux.Handle("GET /api/verify/status", s.require("customer", http.HandlerFunc(s.queryVerifyStatus)))

	mux.Handle("GET /static/", http.StripPrefix("/static/", http.FileServer(web)))
	mux.HandleFunc("GET /site.js", s.siteJS)
	mux.Handle("GET /uploads/", http.StripPrefix("/uploads/", http.FileServer(http.Dir(uploadDir))))
	mux.HandleFunc("GET /", s.index)
	s.handler = securityHeaders(recoverer(mux))
	return s
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) { s.handler.ServeHTTP(w, r) }

func (s *Server) index(w http.ResponseWriter, r *http.Request) {
	if strings.HasPrefix(r.URL.Path, "/api/") {
		fail(w, http.StatusNotFound, "接口不存在")
		return
	}
	if s.adminPath != "admin" && (r.URL.Path == "/admin" || strings.HasPrefix(r.URL.Path, "/admin/")) {
		http.NotFound(w, r)
		return
	}
	f, err := s.web.Open("index.html")
	if err != nil {
		http.Error(w, "web assets missing", http.StatusInternalServerError)
		return
	}
	defer f.Close()
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	io.Copy(w, f)
}

func (s *Server) siteJS(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
	w.Write([]byte("window.MINIIDC_BOOT="))
	json.NewEncoder(w).Encode(s.sitePublic(r.Context()))
	w.Write([]byte(";"))
}

func (s *Server) siteInfo(w http.ResponseWriter, r *http.Request) {
	reply(w, 200, s.sitePublic(r.Context()))
}

func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "same-origin")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; style-src 'self'; script-src 'self'; connect-src 'self'; img-src 'self' data:")
		next.ServeHTTP(w, r)
	})
}

func recoverer(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if v := recover(); v != nil {
				log.Printf("panic: %v", v)
				fail(w, 500, "服务器内部错误")
			}
		}()
		next.ServeHTTP(w, r)
	})
}

func decode(w http.ResponseWriter, r *http.Request, dst any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	d := json.NewDecoder(r.Body)
	d.DisallowUnknownFields()
	if err := d.Decode(dst); err != nil {
		fail(w, http.StatusBadRequest, "请求格式不正确")
		return false
	}
	return true
}

func reply(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(v)
}
func fail(w http.ResponseWriter, code int, msg string) {
	reply(w, code, map[string]string{"error": msg})
}
func databaseError(w http.ResponseWriter, err error) {
	log.Printf("database: %v", err)
	fail(w, 500, "数据库操作失败")
}

func parseID(r *http.Request) (int64, error) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id < 1 {
		return 0, errors.New("invalid id")
	}
	return id, nil
}

type scanner interface{ Scan(...any) error }
type principal struct {
	ID       int64  `json:"id"`
	Username string `json:"username"`
	Role     string `json:"role"`
	JTI      string `json:"-"`
}
type contextKey byte

const principalKey contextKey = 1

func actor(ctx context.Context) principal { return ctx.Value(principalKey).(principal) }

type publicSite struct {
	SiteName         string `json:"site_name"`
	IconURL          string `json:"icon_url"`
	SupportQRURL     string `json:"support_qr_url"`
	SupportQREnabled bool   `json:"support_qr_enabled"`
	DefaultTemplate  string `json:"default_template"`
	AdminPath        string `json:"admin_path"`
	VerifyEnabled    bool   `json:"verify_enabled"`
	Announcement     string `json:"announcement"`
}

func (s *Server) sitePublic(ctx context.Context) publicSite {
	info := publicSite{SiteName: "MiniIDC", DefaultTemplate: "default", AdminPath: s.adminPath}
	var supportURL string
	if err := s.db.QueryRowContext(ctx, `SELECT site_name,icon_path,support_qr_path,support_qr_enabled,default_template,verify_enabled,announcement FROM upstream_config WHERE id=1`).Scan(&info.SiteName, &info.IconURL, &supportURL, &info.SupportQREnabled, &info.DefaultTemplate, &info.VerifyEnabled, &info.Announcement); err == nil && info.SupportQREnabled {
		info.SupportQRURL = supportURL
	}
	if info.SiteName == "" {
		info.SiteName = "MiniIDC"
	}
	if info.DefaultTemplate != "jidian" {
		info.DefaultTemplate = "default"
	}
	return info
}
