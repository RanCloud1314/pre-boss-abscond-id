package httpapi

import (
	"context"
	"database/sql"
	"encoding/base64"
	"log"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/skip2/go-qrcode"
)

const verifyTimeout = 5 * time.Minute

func logf(format string, args ...any) { log.Printf("verify: "+format, args...) }

var idcardRe = regexp.MustCompile(`^\d{15}(\d{2}[0-9Xx])?$`)

type verifyConfig struct {
	Enabled      bool
	GraceHours   int
	AppID        string
	AppKey       string
	Announcement string
}

func (s *Server) loadVerifyConfig(ctx context.Context) verifyConfig {
	var vc verifyConfig
	err := s.db.QueryRowContext(ctx, `SELECT verify_enabled,verify_grace_hours,verify_app_id,verify_app_key,announcement FROM upstream_config WHERE id=1`).Scan(&vc.Enabled, &vc.GraceHours, &vc.AppID, &vc.AppKey, &vc.Announcement)
	if err != nil {
		logf("load verify config: %v", err)
	}
	if vc.GraceHours < 1 {
		vc.GraceHours = 24
	}
	return vc
}

// requireVerifyForUser sets a verification deadline for an unverified customer
// who owns a machine requiring verification. An existing future deadline is kept.
func (s *Server) requireVerifyForUser(ctx context.Context, customerID int64) {
	var status int
	var deadline sql.NullTime
	err := s.db.QueryRowContext(ctx, `SELECT verify_status,certify_deadline FROM users WHERE id=$1`, customerID).Scan(&status, &deadline)
	if err != nil || status == 1 || customerID < 1 {
		return
	}
	if deadline.Valid {
		return
	}
	vc := s.loadVerifyConfig(ctx)
	d := time.Now().Add(time.Duration(vc.GraceHours) * time.Hour)
	if _, err := s.db.ExecContext(ctx, `UPDATE users SET certify_deadline=$1 WHERE id=$2`, d, customerID); err != nil {
		logf("set verify deadline: %v", err)
	}
}

func (s *Server) clearVerifyDeadlineIfUnused(ctx context.Context, customerID int64) {
	if customerID < 1 {
		return
	}
	var required bool
	err := s.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM hosts WHERE customer_id=$1 AND verify_required=1)`, customerID).Scan(&required)
	if err == nil && !required {
		if _, err = s.db.ExecContext(ctx, `UPDATE users SET certify_deadline=NULL WHERE id=$1 AND verify_status!=1`, customerID); err != nil {
			logf("clear unused verify deadline: %v", err)
		}
	}
}

func (s *Server) markCustomerVerified(ctx context.Context, customerID int64) error {
	_, err := s.db.ExecContext(ctx, `UPDATE users SET verify_status=1,certify_id='',certify_deadline=NULL,verify_updated_at=CURRENT_TIMESTAMP WHERE id=$1`, customerID)
	return err
}

func (s *Server) syncPendingVerification(ctx context.Context, customerID int64, status int, certifyID string, vc verifyConfig) (bool, error) {
	if status == 1 {
		return true, nil
	}
	if status != 2 || certifyID == "" || vc.AppID == "" || vc.AppKey == "" {
		return false, nil
	}
	passed, err := s.verify.QueryCertifyStatus(ctx, vc.AppID, vc.AppKey, certifyID)
	if err != nil {
		return false, err
	}
	if !passed {
		return false, nil
	}
	if err = s.markCustomerVerified(ctx, customerID); err != nil {
		logf("sync verified status: %v", err)
		return false, err
	}
	return true, nil
}

// verifyBlocked reports whether a host's power actions must be rejected because
// the owning customer has not completed the required real-name verification.
func (s *Server) verifyBlocked(ctx context.Context, h hostRecord) bool {
	if h.CustomerID == nil {
		return false
	}
	vc := s.loadVerifyConfig(ctx)
	if !vc.Enabled || !h.VerifyRequired {
		return false
	}
	var status int
	var certifyID string
	var deadline sql.NullTime
	err := s.db.QueryRowContext(ctx, `SELECT verify_status,certify_id,certify_deadline FROM users WHERE id=$1`, *h.CustomerID).Scan(&status, &certifyID, &deadline)
	if err != nil {
		return false
	}
	verified, queryErr := s.syncPendingVerification(ctx, *h.CustomerID, status, certifyID, vc)
	if verified || status == 2 && queryErr != nil {
		return false
	}
	if !deadline.Valid {
		s.requireVerifyForUser(ctx, *h.CustomerID)
		return false
	}
	return !deadline.Time.After(time.Now())
}

// customer own verification endpoints

func (s *Server) myVerify(w http.ResponseWriter, r *http.Request) {
	p := actor(r.Context())
	vc := s.loadVerifyConfig(r.Context())
	var status int
	var name, idcard, certifyID string
	var deadline, updated sql.NullTime
	err := s.db.QueryRowContext(r.Context(), `SELECT verify_status,verify_name,verify_idcard,certify_id,certify_deadline,verify_updated_at FROM users WHERE id=$1`, p.ID).Scan(&status, &name, &idcard, &certifyID, &deadline, &updated)
	if err != nil {
		databaseError(w, err)
		return
	}
	// A customer may finish Alipay verification after closing the QR page. Sync
	// pending records here so a later login immediately reflects the result.
	verified, _ := s.syncPendingVerification(r.Context(), p.ID, status, certifyID, vc)
	if verified {
		status = 1
		certifyID = ""
		deadline = sql.NullTime{}
		updated = sql.NullTime{Time: time.Now(), Valid: true}
	}
	var required bool
	_ = s.db.QueryRowContext(r.Context(), `SELECT EXISTS(SELECT 1 FROM hosts WHERE customer_id=$1 AND verify_required=1)`, p.ID).Scan(&required)
	if vc.Enabled && required && status != 1 && !deadline.Valid {
		s.requireVerifyForUser(r.Context(), p.ID)
		_ = s.db.QueryRowContext(r.Context(), `SELECT certify_deadline FROM users WHERE id=$1`, p.ID).Scan(&deadline)
	}
	var dl, upd any
	if deadline.Valid {
		dl = deadline.Time
	}
	if updated.Valid {
		upd = updated.Time
	}
	reply(w, 200, map[string]any{
		"verify_enabled":    vc.Enabled,
		"verify_required":   vc.Enabled && required,
		"verify_status":     status,
		"verify_name":       name,
		"verify_idcard":     idcard,
		"certify_id":        certifyID,
		"certify_deadline":  dl,
		"verify_updated_at": upd,
		"grace_hours":       vc.GraceHours,
	})
}

func (s *Server) initVerify(w http.ResponseWriter, r *http.Request) {
	p := actor(r.Context())
	var in struct{ Name, Idcard string }
	if !decode(w, r, &in) {
		return
	}
	in.Name = strings.TrimSpace(in.Name)
	in.Idcard = strings.TrimSpace(in.Idcard)
	if len([]rune(in.Name)) < 2 || len([]rune(in.Name)) > 50 {
		fail(w, 400, "请填写真实姓名")
		return
	}
	if !idcardRe.MatchString(in.Idcard) {
		fail(w, 400, "身份证号码格式不正确")
		return
	}
	vc := s.loadVerifyConfig(r.Context())
	if !vc.Enabled {
		fail(w, 400, "实名认证暂未开启")
		return
	}
	if vc.AppID == "" || vc.AppKey == "" {
		fail(w, 400, "后台尚未配置实名认证应用，请联系管理员")
		return
	}
	certifyID, err := s.verify.InitCertify(r.Context(), vc.AppID, vc.AppKey, in.Name, in.Idcard)
	if err != nil {
		fail(w, 502, "实名认证初始化失败: "+err.Error())
		return
	}
	s.requireVerifyForUser(r.Context(), p.ID)
	if _, err = s.db.ExecContext(r.Context(), `UPDATE users SET verify_status=2,verify_name=$1,verify_idcard=$2,certify_id=$3 WHERE id=$4`, in.Name, in.Idcard, certifyID, p.ID); err != nil {
		databaseError(w, err)
		return
	}
	certifyURL := s.verify.CertifyURL(vc.AppID, vc.AppKey, certifyID)
	qr, err := qrcode.Encode(certifyURL, qrcode.Medium, 256)
	if err != nil {
		fail(w, 500, "生成认证二维码失败")
		return
	}
	expire := time.Now().Add(verifyTimeout)
	reply(w, 200, map[string]any{
		"certify_id":  certifyID,
		"certify_url": certifyURL,
		"qr_base64":   "data:image/png;base64," + base64.StdEncoding.EncodeToString(qr),
		"expire_at":   expire,
	})
}

func (s *Server) queryVerifyStatus(w http.ResponseWriter, r *http.Request) {
	p := actor(r.Context())
	var certifyID string
	err := s.db.QueryRowContext(r.Context(), `SELECT certify_id FROM users WHERE id=$1`, p.ID).Scan(&certifyID)
	if err != nil {
		databaseError(w, err)
		return
	}
	if certifyID == "" {
		reply(w, 200, map[string]any{"status": 0, "msg": "尚未发起实名认证"})
		return
	}
	vc := s.loadVerifyConfig(r.Context())
	if vc.AppID == "" || vc.AppKey == "" {
		reply(w, 200, map[string]any{"status": 2, "msg": "后台尚未配置实名认证应用"})
		return
	}
	passed, err := s.verify.QueryCertifyStatus(r.Context(), vc.AppID, vc.AppKey, certifyID)
	if err != nil {
		reply(w, 200, map[string]any{"status": 2, "msg": err.Error()})
		return
	}
	if passed {
		if err = s.markCustomerVerified(r.Context(), p.ID); err != nil {
			databaseError(w, err)
			return
		}
		reply(w, 200, map[string]any{"status": 1, "msg": "支付宝实名认证已通过"})
		return
	}
	reply(w, 200, map[string]any{"status": 2, "msg": "认证进行中，请在支付宝中完成认证"})
}

// admin endpoints

func (s *Server) getVerifyConfig(w http.ResponseWriter, r *http.Request) {
	vc := s.loadVerifyConfig(r.Context())
	reply(w, 200, map[string]any{
		"verify_enabled":     vc.Enabled,
		"grace_hours":        vc.GraceHours,
		"app_id":             vc.AppID,
		"app_key_configured": vc.AppKey != "",
		"announcement":       vc.Announcement,
	})
}

func (s *Server) saveVerifyConfig(w http.ResponseWriter, r *http.Request) {
	var in struct {
		VerifyEnabled bool   `json:"verify_enabled"`
		GraceHours    int    `json:"grace_hours"`
		AppID         string `json:"app_id"`
		AppKey        string `json:"app_key"`
		Announcement  string `json:"announcement"`
	}
	if !decode(w, r, &in) {
		return
	}
	if in.GraceHours < 1 || in.GraceHours > 24*365 {
		fail(w, 400, "认证时限需为 1 到 8760 小时")
		return
	}
	old := s.loadVerifyConfig(r.Context())
	in.AppID = strings.TrimSpace(in.AppID)
	if in.AppKey == "" {
		in.AppKey = old.AppKey
	}
	in.Announcement = strings.TrimSpace(in.Announcement)
	_, err := s.db.ExecContext(r.Context(), `UPDATE upstream_config SET verify_enabled=$1,verify_grace_hours=$2,verify_app_id=$3,verify_app_key=$4,announcement=$5,updated_at=CURRENT_TIMESTAMP WHERE id=1`, in.VerifyEnabled, in.GraceHours, in.AppID, in.AppKey, in.Announcement)
	if err != nil {
		databaseError(w, err)
		return
	}
	if !old.Enabled && in.VerifyEnabled {
		s.enableVerifyEnforcement(r.Context())
	}
	s.logOperation(r, "verify.settings", map[string]any{"verify_enabled": in.VerifyEnabled, "grace_hours": in.GraceHours, "app_id": in.AppID})
	reply(w, 200, map[string]bool{"ok": true})
}

func (s *Server) setCustomerVerify(w http.ResponseWriter, r *http.Request) {
	id, err := parseID(r)
	if err != nil {
		fail(w, 400, "客户 ID 不正确")
		return
	}
	var in struct {
		VerifyStatus int `json:"verify_status"`
	}
	if !decode(w, r, &in) {
		return
	}
	if in.VerifyStatus != 0 && in.VerifyStatus != 1 {
		fail(w, 400, "认证状态不正确")
		return
	}
	res, err := s.db.ExecContext(r.Context(), `UPDATE users SET verify_status=$1,certify_id='',certify_deadline=NULL,verify_updated_at=CURRENT_TIMESTAMP WHERE id=$2 AND role='customer'`, in.VerifyStatus, id)
	if err != nil {
		databaseError(w, err)
		return
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		fail(w, 404, "客户不存在")
		return
	}
	s.logOperation(r, "customer.verify", map[string]any{"customer_id": id, "verify_status": in.VerifyStatus})
	if in.VerifyStatus == 0 {
		var required bool
		_ = s.db.QueryRowContext(r.Context(), `SELECT EXISTS(SELECT 1 FROM hosts WHERE customer_id=$1 AND verify_required=1)`, id).Scan(&required)
		if required && s.loadVerifyConfig(r.Context()).Enabled {
			s.requireVerifyForUser(r.Context(), id)
		}
	}
	reply(w, 200, map[string]bool{"ok": true})
}

// enableVerifyEnforcement marks every assigned host as requiring verification
// and starts the grace deadline for their unverified owners.
func (s *Server) enableVerifyEnforcement(ctx context.Context) {
	if _, err := s.db.ExecContext(ctx, `UPDATE hosts SET verify_required=1,updated_at=CURRENT_TIMESTAMP WHERE customer_id IS NOT NULL`); err != nil {
		logf("enable verify enforcement: %v", err)
	}
	vc := s.loadVerifyConfig(ctx)
	deadline := time.Now().Add(time.Duration(vc.GraceHours) * time.Hour)
	if _, err := s.db.ExecContext(ctx, `UPDATE users SET certify_deadline=$1 WHERE role='customer' AND verify_status!=1 AND EXISTS(SELECT 1 FROM hosts WHERE hosts.customer_id=users.id AND hosts.verify_required=1)`, deadline); err != nil {
		logf("enable verify deadlines: %v", err)
	}
}
