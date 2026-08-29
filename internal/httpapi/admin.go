package httpapi

import (
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"
)

func (s *Server) dashboard(w http.ResponseWriter, r *http.Request) {
	var hosts, assigned, customers, expiring, expired int
	var income, cost float64
	now := time.Now().Unix()
	err := s.db.QueryRowContext(r.Context(), `SELECT (SELECT count(*) FROM hosts),(SELECT count(*) FROM hosts WHERE customer_id IS NOT NULL),(SELECT count(*) FROM users WHERE role='customer'),(SELECT count(*) FROM hosts WHERE next_due>0 AND next_due<$1),(SELECT count(*) FROM hosts WHERE next_due>0 AND next_due<$2),COALESCE(SUM(COALESCE(display_amount,cost_amount)),0),COALESCE(SUM(cost_amount),0) FROM hosts`, time.Now().Add(30*24*time.Hour).Unix(), now).Scan(&hosts, &assigned, &customers, &expiring, &expired, &income, &cost)
	if err != nil {
		databaseError(w, err)
		return
	}
	profit := income - cost
	margin := 0.0
	if income > 0 {
		margin = profit / income
	}
	funds, upErr := s.upstream.GetFunds(r.Context())
	result := map[string]any{"hosts": hosts, "assigned": assigned, "unassigned": hosts - assigned, "customers": customers, "expiring": expiring, "expired": expired, "income": income, "cost": cost, "profit": profit, "profit_margin": margin, "upstream_ok": upErr == nil, "funds": funds}
	if upErr != nil {
		result["upstream_error"] = upErr.Error()
	}
	reply(w, 200, result)
}

func (s *Server) getSettings(w http.ResponseWriter, r *http.Request) {
	var base, account, secret, renewQR, supportQR, siteName, icon, tmpl string
	var insecure, supportEnabled bool
	if err := s.db.QueryRowContext(r.Context(), `SELECT base_url,account,secret_key,insecure_tls,renew_qr_path,support_qr_path,support_qr_enabled,site_name,icon_path,default_template FROM upstream_config WHERE id=1`).Scan(&base, &account, &secret, &insecure, &renewQR, &supportQR, &supportEnabled, &siteName, &icon, &tmpl); err != nil {
		databaseError(w, err)
		return
	}
	reply(w, 200, map[string]any{"base_url": base, "account": account, "secret_configured": secret != "", "insecure_tls": insecure, "renew_qr_url": renewQR, "support_qr_url": supportQR, "support_qr_enabled": supportEnabled, "site_name": siteName, "icon_url": icon, "default_template": normalizeTemplate(tmpl)})
}

func (s *Server) saveSettings(w http.ResponseWriter, r *http.Request) {
	var in struct {
		BaseURL     string `json:"base_url"`
		Account     string `json:"account"`
		Secret      string `json:"secret"`
		InsecureTLS bool   `json:"insecure_tls"`
		SiteName    string `json:"site_name"`
		SupportOn   bool   `json:"support_qr_enabled"`
		Template    string `json:"default_template"`
	}
	if !decode(w, r, &in) {
		return
	}
	in.BaseURL = strings.TrimRight(strings.TrimSpace(in.BaseURL), "/")
	in.Account = strings.TrimSpace(in.Account)
	in.SiteName = strings.TrimSpace(in.SiteName)
	if in.SiteName == "" {
		in.SiteName = "MiniIDC"
	}
	in.Template = normalizeTemplate(in.Template)
	u, err := url.Parse(in.BaseURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		fail(w, 400, "上游地址格式不正确")
		return
	}
	var oldSecret string
	if err = s.db.QueryRowContext(r.Context(), `SELECT secret_key FROM upstream_config WHERE id=1`).Scan(&oldSecret); err != nil {
		databaseError(w, err)
		return
	}
	if in.Secret == "" {
		in.Secret = oldSecret
	}
	_, err = s.db.ExecContext(r.Context(), `UPDATE upstream_config SET base_url=$1,account=$2,secret_key=$3,insecure_tls=$4,site_name=$5,support_qr_enabled=$6,default_template=$7,jwt='',jwt_expire_at=NULL,updated_at=CURRENT_TIMESTAMP WHERE id=1`, in.BaseURL, in.Account, in.Secret, in.InsecureTLS, in.SiteName, in.SupportOn, in.Template)
	if err != nil {
		databaseError(w, err)
		return
	}
	s.upstream.Configure(in.BaseURL, in.Account, in.Secret, in.InsecureTLS)
	s.logOperation(r, "settings.update", map[string]any{"base_url": in.BaseURL, "account": in.Account, "insecure_tls": in.InsecureTLS, "site_name": in.SiteName, "default_template": in.Template})
	reply(w, 200, map[string]bool{"ok": true})
}

func (s *Server) testSettings(w http.ResponseWriter, r *http.Request) {
	if err := s.upstream.Login(r.Context()); err != nil {
		fail(w, 502, err.Error())
		return
	}
	reply(w, 200, map[string]bool{"ok": true})
}

func (s *Server) uploadRenewQR(w http.ResponseWriter, r *http.Request) {
	s.uploadSettingImage(w, r, "qr", "renew_qr", "renew_qr_path", "renew_qr_url", "settings.renew_qr")
}

func (s *Server) uploadSupportQR(w http.ResponseWriter, r *http.Request) {
	s.uploadSettingImage(w, r, "qr", "support_qr", "support_qr_path", "support_qr_url", "settings.support_qr")
}

func (s *Server) uploadIcon(w http.ResponseWriter, r *http.Request) {
	s.uploadSettingImage(w, r, "icon", "site_icon", "icon_path", "icon_url", "settings.icon")
}

func (s *Server) deleteRenewQR(w http.ResponseWriter, r *http.Request) {
	s.deleteSettingImage(w, r, "renew_qr_path", "", "settings.renew_qr_delete")
}

func (s *Server) deleteSupportQR(w http.ResponseWriter, r *http.Request) {
	s.deleteSettingImage(w, r, "support_qr_path", "support_qr_enabled=false,", "settings.support_qr_delete")
}

func (s *Server) deleteIcon(w http.ResponseWriter, r *http.Request) {
	s.deleteSettingImage(w, r, "icon_path", "", "settings.icon_delete")
}

func (s *Server) listCustomers(w http.ResponseWriter, r *http.Request) {
	rows, err := s.db.QueryContext(r.Context(), `SELECT u.id,u.username,u.email,u.status,u.created_at,u.verify_status,u.verify_name,u.verify_idcard,u.verify_updated_at,count(h.id) FROM users u LEFT JOIN hosts h ON h.customer_id=u.id WHERE u.role='customer' GROUP BY u.id ORDER BY u.id DESC`)
	if err != nil {
		databaseError(w, err)
		return
	}
	defer rows.Close()
	items := []map[string]any{}
	for rows.Next() {
		var id, count int64
		var username, email, status string
		var verifyStatus int
		var verifyName, verifyIdcard string
		var created time.Time
		var verifyUpdated sql.NullTime
		if err = rows.Scan(&id, &username, &email, &status, &created, &verifyStatus, &verifyName, &verifyIdcard, &verifyUpdated, &count); err != nil {
			databaseError(w, err)
			return
		}
		var updated any
		if verifyUpdated.Valid {
			updated = verifyUpdated.Time
		}
		items = append(items, map[string]any{"id": id, "username": username, "email": email, "status": status, "created_at": created, "host_count": count, "verify_status": verifyStatus, "verify_name": verifyName, "verify_idcard": verifyIdcard, "verify_updated_at": updated})
	}
	reply(w, 200, items)
}

func (s *Server) createCustomer(w http.ResponseWriter, r *http.Request) {
	var in struct{ Username, Email, Password string }
	if !decode(w, r, &in) {
		return
	}
	in.Username = strings.TrimSpace(in.Username)
	in.Email = strings.ToLower(strings.TrimSpace(in.Email))
	if len(in.Username) < 3 || len(in.Password) < 8 || len(in.Password) > 72 || !strings.Contains(in.Email, "@") {
		fail(w, 400, "请填写有效用户名、邮箱和 8 到 72 位密码")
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
	s.logOperation(r, "customer.create", map[string]any{"customer_id": id})
	reply(w, 201, map[string]any{"id": id})
}

func (s *Server) updateCustomer(w http.ResponseWriter, r *http.Request) {
	id, err := parseID(r)
	if err != nil {
		fail(w, 400, "客户 ID 不正确")
		return
	}
	var in struct{ Status string }
	if !decode(w, r, &in) {
		return
	}
	if in.Status != "active" && in.Status != "disabled" {
		fail(w, 400, "状态不正确")
		return
	}
	res, err := s.db.ExecContext(r.Context(), `UPDATE users SET status=$1 WHERE id=$2 AND role='customer'`, in.Status, id)
	if err != nil {
		databaseError(w, err)
		return
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		fail(w, 404, "客户不存在")
		return
	}
	if in.Status == "disabled" {
		s.db.ExecContext(r.Context(), `DELETE FROM sessions WHERE user_id=$1`, id)
	}
	s.logOperation(r, "customer.status", map[string]any{"customer_id": id, "status": in.Status})
	reply(w, 200, map[string]bool{"ok": true})
}

func (s *Server) resetCustomerPassword(w http.ResponseWriter, r *http.Request) {
	id, err := parseID(r)
	if err != nil {
		fail(w, 400, "客户 ID 不正确")
		return
	}
	var in struct{ Password string }
	if !decode(w, r, &in) {
		return
	}
	if len(in.Password) < 8 || len(in.Password) > 72 {
		fail(w, 400, "新密码需为 8 到 72 位")
		return
	}
	hash, _ := bcrypt.GenerateFromPassword([]byte(in.Password), bcrypt.DefaultCost)
	res, err := s.db.ExecContext(r.Context(), `UPDATE users SET password_hash=$1 WHERE id=$2 AND role='customer'`, hash, id)
	if err != nil {
		databaseError(w, err)
		return
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		fail(w, 404, "客户不存在")
		return
	}
	s.db.ExecContext(r.Context(), `DELETE FROM sessions WHERE user_id=$1`, id)
	s.logOperation(r, "customer.password_reset", map[string]any{"customer_id": id})
	reply(w, 200, map[string]bool{"ok": true})
}

func (s *Server) listLogs(w http.ResponseWriter, r *http.Request) {
	rows, err := s.db.QueryContext(r.Context(), `SELECT l.id,coalesce(u.username,''),l.action,l.detail,l.created_at FROM operation_logs l LEFT JOIN users u ON u.id=l.admin_id ORDER BY l.id DESC LIMIT 200`)
	if err != nil {
		databaseError(w, err)
		return
	}
	defer rows.Close()
	items := []map[string]any{}
	for rows.Next() {
		var id int64
		var username, action, detail string
		var created time.Time
		if err = rows.Scan(&id, &username, &action, &detail, &created); err != nil {
			databaseError(w, err)
			return
		}
		items = append(items, map[string]any{"id": id, "username": username, "action": action, "detail": detail, "created_at": created})
	}
	reply(w, 200, items)
}

func (s *Server) logOperation(r *http.Request, action string, detail any) {
	raw, _ := json.Marshal(detail)
	p := actor(r.Context())
	if _, err := s.db.ExecContext(r.Context(), `INSERT INTO operation_logs(admin_id,action,detail) VALUES($1,$2,$3)`, p.ID, action, string(raw)); err != nil {
		log.Printf("operation log: %v", err)
	}
}

func (s *Server) uploadSettingImage(w http.ResponseWriter, r *http.Request, field, stem, column, responseKey, action string) {
	r.Body = http.MaxBytesReader(w, r.Body, 3<<20)
	file, _, err := r.FormFile(field)
	if err != nil {
		fail(w, 400, "请选择图片")
		return
	}
	defer file.Close()
	raw, err := io.ReadAll(io.LimitReader(file, 2<<20+1))
	if err != nil {
		fail(w, 400, "读取图片失败")
		return
	}
	if len(raw) == 0 || len(raw) > 2<<20 {
		fail(w, 400, "图片大小需小于 2MB")
		return
	}
	ext := imageExt(raw)
	if ext == "" {
		fail(w, 400, "仅支持 png、jpg、gif、webp 图片")
		return
	}
	if err = os.MkdirAll(uploadDir, 0755); err != nil {
		databaseError(w, err)
		return
	}
	url := "/uploads/" + stem + ext
	if err = os.WriteFile(filepath.Join(uploadDir, stem+ext), raw, 0644); err != nil {
		databaseError(w, err)
		return
	}
	if _, err = s.db.ExecContext(r.Context(), `UPDATE upstream_config SET `+column+`=$1,updated_at=CURRENT_TIMESTAMP WHERE id=1`, url); err != nil {
		databaseError(w, err)
		return
	}
	s.logOperation(r, action, map[string]any{"path": url})
	reply(w, 200, map[string]string{responseKey: url})
}

func (s *Server) deleteSettingImage(w http.ResponseWriter, r *http.Request, column, extraSet, action string) {
	var old string
	_ = s.db.QueryRowContext(r.Context(), `SELECT `+column+` FROM upstream_config WHERE id=1`).Scan(&old)
	if old != "" {
		_ = os.Remove(filepath.Join(uploadDir, filepath.Base(old)))
	}
	if _, err := s.db.ExecContext(r.Context(), `UPDATE upstream_config SET `+column+`='',`+extraSet+`updated_at=CURRENT_TIMESTAMP WHERE id=1`); err != nil {
		databaseError(w, err)
		return
	}
	s.logOperation(r, action, map[string]any{})
	reply(w, 200, map[string]bool{"ok": true})
}

func (s *Server) renewQRURL(ctx context.Context) string {
	var path string
	_ = s.db.QueryRowContext(ctx, `SELECT renew_qr_path FROM upstream_config WHERE id=1`).Scan(&path)
	return path
}

func imageExt(raw []byte) string {
	contentType := http.DetectContentType(raw[:min(len(raw), 512)])
	switch contentType {
	case "image/png":
		return ".png"
	case "image/jpeg":
		return ".jpg"
	case "image/gif":
		return ".gif"
	case "image/webp":
		return ".webp"
	}
	if len(raw) >= 12 && string(raw[:4]) == "RIFF" && string(raw[8:12]) == "WEBP" {
		return ".webp"
	}
	return ""
}

func normalizeTemplate(v string) string {
	if v == "jidian" {
		return "jidian"
	}
	return "default"
}
