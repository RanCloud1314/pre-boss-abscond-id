package httpapi

import (
	"context"
	"database/sql"
	"encoding/json"
	"log"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const hostColumns = `h.id,h.idcsmart_host_id,h.customer_id,coalesce(u.username,''),h.domain,h.product_name,h.ip,h.assigned_ips,h.os,h.status,h.next_due,h.reg_date,h.username,h.password,h.port,h.billing_cycle,h.billing_cycle_label,h.amount,h.cost_amount,h.display_amount,h.module_buttons,h.remark,h.verify_required,h.last_synced_at,h.created_at`

var amountNumber = regexp.MustCompile(`\d+(?:,\d{3})*(?:\.\d+)?|\d+(?:\.\d+)?`)

type hostRecord struct {
	ID             int64           `json:"id"`
	IdcsmartHostID    int64           `json:"idcsmart_host_id"`
	CustomerID     *int64          `json:"customer_id"`
	CustomerName   string          `json:"customer_name"`
	Domain         string          `json:"domain"`
	ProductName    string          `json:"product_name"`
	IP             string          `json:"ip"`
	AssignedIPs    json.RawMessage `json:"assigned_ips"`
	OS             string          `json:"os"`
	Status         string          `json:"status"`
	NextDue        int64           `json:"next_due"`
	RegDate        int64           `json:"reg_date"`
	Username       string          `json:"username"`
	Password       string          `json:"password"`
	Port           int             `json:"port"`
	BillingCycle   string          `json:"billing_cycle"`
	BillingLabel   string          `json:"billing_cycle_label"`
	Amount         string          `json:"amount"`
	CostAmount     float64         `json:"cost_amount,omitempty"`
	DisplayAmount  *float64        `json:"display_amount,omitempty"`
	CustomerAmount float64         `json:"customer_amount"`
	ProfitAmount   float64         `json:"profit_amount,omitempty"`
	ProfitMargin   float64         `json:"profit_margin,omitempty"`
	ModuleButtons  json.RawMessage `json:"module_buttons"`
	Remark         string          `json:"remark"`
	VerifyRequired bool            `json:"verify_required"`
	RenewQRURL     string          `json:"renew_qr_url,omitempty"`
	LastSyncedAt   *time.Time      `json:"last_synced_at"`
	CreatedAt      time.Time       `json:"created_at"`
}

func scanHost(row scanner) (hostRecord, error) {
	var h hostRecord
	var cid sql.NullInt64
	var assigned, buttons string
	var synced sql.NullTime
	var display sql.NullFloat64
	err := row.Scan(&h.ID, &h.IdcsmartHostID, &cid, &h.CustomerName, &h.Domain, &h.ProductName, &h.IP, &assigned, &h.OS, &h.Status, &h.NextDue, &h.RegDate, &h.Username, &h.Password, &h.Port, &h.BillingCycle, &h.BillingLabel, &h.Amount, &h.CostAmount, &display, &buttons, &h.Remark, &h.VerifyRequired, &synced, &h.CreatedAt)
	if err != nil {
		return h, err
	}
	if cid.Valid {
		h.CustomerID = &cid.Int64
	}
	if display.Valid {
		h.DisplayAmount = &display.Float64
	}
	h.CustomerAmount = h.CostAmount
	if h.DisplayAmount != nil {
		h.CustomerAmount = *h.DisplayAmount
	}
	h.ProfitAmount = h.CustomerAmount - h.CostAmount
	if h.CustomerAmount > 0 {
		h.ProfitMargin = h.ProfitAmount / h.CustomerAmount
	}
	if synced.Valid {
		h.LastSyncedAt = &synced.Time
	}
	h.AssignedIPs = json.RawMessage(assigned)
	h.ModuleButtons = json.RawMessage(buttons)
	return h, err
}

func (s *Server) listAdminHosts(w http.ResponseWriter, r *http.Request) { s.listHosts(w, r, 0) }
func (s *Server) listMyHosts(w http.ResponseWriter, r *http.Request) {
	p := actor(r.Context())
	if p.Role == "admin" {
		s.listHosts(w, r, 0)
	} else {
		s.listHosts(w, r, p.ID)
	}
}
func (s *Server) listHosts(w http.ResponseWriter, r *http.Request, customerID int64) {
	q := `SELECT ` + hostColumns + ` FROM hosts h LEFT JOIN users u ON u.id=h.customer_id`
	args := []any{}
	if customerID > 0 {
		q += ` WHERE h.customer_id=$1`
		args = append(args, customerID)
	}
	q += ` ORDER BY h.id DESC`
	rows, err := s.db.QueryContext(r.Context(), q, args...)
	if err != nil {
		databaseError(w, err)
		return
	}
	defer rows.Close()
	items := []hostRecord{}
	for rows.Next() {
		h, e := scanHost(rows)
		if e != nil {
			databaseError(w, e)
			return
		}
		h.Password = ""
		if customerID > 0 {
			sanitizeCustomerHost(&h)
		}
		items = append(items, h)
	}
	reply(w, 200, items)
}

func (s *Server) createHost(w http.ResponseWriter, r *http.Request) {
	var in struct {
		IdcsmartHostID    int64    `json:"idcsmart_host_id"`
		CustomerID     *int64   `json:"customer_id"`
		DisplayAmount  *float64 `json:"display_amount"`
		Remark         string   `json:"remark"`
		VerifyRequired bool     `json:"verify_required"`
	}
	if !decode(w, r, &in) {
		return
	}
	if in.IdcsmartHostID < 1 {
		fail(w, 400, "上游主机 ID 不正确")
		return
	}
	if !s.validCustomer(r, in.CustomerID) {
		fail(w, 400, "客户不存在或已禁用")
		return
	}
	if !validPrice(in.DisplayAmount) {
		fail(w, 400, "客户展示价格不能为负数")
		return
	}
	live, err := s.upstream.GetHost(r.Context(), in.IdcsmartHostID)
	if err != nil {
		fail(w, 502, err.Error())
		return
	}
	if live.ID == 0 {
		live.ID = in.IdcsmartHostID
	}
	var id int64
	assigned, _ := json.Marshal(live.AssignedIPs)
	buttons := live.ModuleButtons
	if len(buttons) == 0 || string(buttons) == "null" {
		buttons = []byte("[]")
	}
	cost := parseAmount(live.Amount)
	err = s.db.QueryRowContext(r.Context(), `INSERT INTO hosts(idcsmart_host_id,customer_id,domain,product_name,ip,assigned_ips,os,status,next_due,reg_date,username,password,port,billing_cycle,billing_cycle_label,amount,cost_amount,display_amount,module_buttons,remark,verify_required,last_synced_at) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,$20,$21,CURRENT_TIMESTAMP) RETURNING id`, in.IdcsmartHostID, in.CustomerID, live.Domain, live.ProductName, live.IP, string(assigned), live.OS, live.Status, live.NextDue, live.RegDate, live.Username, live.Password, live.Port, live.BillingCycle, live.BillingCycle, live.Amount, cost, in.DisplayAmount, string(buttons), strings.TrimSpace(in.Remark), in.VerifyRequired).Scan(&id)
	if err != nil {
		if strings.Contains(err.Error(), "unique") {
			fail(w, 409, "该上游主机已录入")
		} else {
			databaseError(w, err)
		}
		return
	}
	if in.VerifyRequired && in.CustomerID != nil {
		s.requireVerifyForUser(r.Context(), *in.CustomerID)
	}
	s.logOperation(r, "host.create", map[string]any{"host_id": id, "idcsmart_host_id": in.IdcsmartHostID, "customer_id": in.CustomerID, "verify_required": in.VerifyRequired})
	reply(w, 201, map[string]any{"id": id})
}

func (s *Server) updateHost(w http.ResponseWriter, r *http.Request) {
	id, err := parseID(r)
	if err != nil {
		fail(w, 400, "主机 ID 不正确")
		return
	}
	var in struct {
		CustomerID     *int64   `json:"customer_id"`
		DisplayAmount  *float64 `json:"display_amount"`
		Remark         string   `json:"remark"`
		VerifyRequired bool     `json:"verify_required"`
	}
	if !decode(w, r, &in) {
		return
	}
	if !s.validCustomer(r, in.CustomerID) {
		fail(w, 400, "客户不存在或已禁用")
		return
	}
	if !validPrice(in.DisplayAmount) {
		fail(w, 400, "客户展示价格不能为负数")
		return
	}
	var oldCustomer sql.NullInt64
	if err = s.db.QueryRowContext(r.Context(), `SELECT customer_id FROM hosts WHERE id=$1`, id).Scan(&oldCustomer); err != nil {
		if err == sql.ErrNoRows {
			fail(w, 404, "主机不存在")
		} else {
			databaseError(w, err)
		}
		return
	}
	res, err := s.db.ExecContext(r.Context(), `UPDATE hosts SET customer_id=$1,display_amount=$2,remark=$3,verify_required=$4,updated_at=CURRENT_TIMESTAMP WHERE id=$5`, in.CustomerID, in.DisplayAmount, strings.TrimSpace(in.Remark), in.VerifyRequired, id)
	if err != nil {
		databaseError(w, err)
		return
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		fail(w, 404, "主机不存在")
		return
	}
	if in.VerifyRequired && in.CustomerID != nil {
		s.requireVerifyForUser(r.Context(), *in.CustomerID)
	}
	if oldCustomer.Valid {
		s.clearVerifyDeadlineIfUnused(r.Context(), oldCustomer.Int64)
	}
	s.logOperation(r, "host.assign", map[string]any{"host_id": id, "customer_id": in.CustomerID, "display_amount": in.DisplayAmount, "verify_required": in.VerifyRequired})
	reply(w, 200, map[string]bool{"ok": true})
}

func (s *Server) deleteHost(w http.ResponseWriter, r *http.Request) {
	id, err := parseID(r)
	if err != nil {
		fail(w, 400, "主机 ID 不正确")
		return
	}
	var customer sql.NullInt64
	if err = s.db.QueryRowContext(r.Context(), `SELECT customer_id FROM hosts WHERE id=$1`, id).Scan(&customer); err != nil {
		if err == sql.ErrNoRows {
			fail(w, 404, "主机不存在")
		} else {
			databaseError(w, err)
		}
		return
	}
	res, err := s.db.ExecContext(r.Context(), `DELETE FROM hosts WHERE id=$1`, id)
	if err != nil {
		databaseError(w, err)
		return
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		fail(w, 404, "主机不存在")
		return
	}
	if customer.Valid {
		s.clearVerifyDeadlineIfUnused(r.Context(), customer.Int64)
	}
	s.logOperation(r, "host.delete", map[string]any{"host_id": id})
	reply(w, 200, map[string]bool{"ok": true})
}

func (s *Server) refreshHost(w http.ResponseWriter, r *http.Request) {
	id, err := parseID(r)
	if err != nil {
		fail(w, 400, "主机 ID 不正确")
		return
	}
	h, err := s.hostFor(r, id)
	if err != nil {
		fail(w, 404, "主机不存在")
		return
	}
	if err = s.syncHost(r.Context(), h); err != nil {
		fail(w, 502, err.Error())
		return
	}
	s.logOperation(r, "host.refresh", map[string]any{"host_id": id})
	reply(w, 200, map[string]bool{"ok": true})
}

func (s *Server) refreshAllHosts(w http.ResponseWriter, r *http.Request) {
	rows, err := s.db.QueryContext(r.Context(), `SELECT `+hostColumns+` FROM hosts h LEFT JOIN users u ON u.id=h.customer_id ORDER BY h.id`)
	if err != nil {
		databaseError(w, err)
		return
	}
	items := []hostRecord{}
	for rows.Next() {
		h, e := scanHost(rows)
		if e != nil {
			rows.Close()
			databaseError(w, e)
			return
		}
		items = append(items, h)
	}
	rows.Close()
	ok, failed := 0, 0
	for _, h := range items {
		if s.syncHost(r.Context(), h) != nil {
			failed++
		} else {
			ok++
		}
	}
	s.logOperation(r, "host.refresh_all", map[string]int{"ok": ok, "failed": failed})
	reply(w, 200, map[string]int{"ok": ok, "failed": failed})
}

func (s *Server) getHost(w http.ResponseWriter, r *http.Request) {
	id, err := parseID(r)
	if err != nil {
		fail(w, 400, "主机 ID 不正确")
		return
	}
	h, err := s.hostFor(r, id)
	if err != nil {
		fail(w, 404, "主机不存在")
		return
	}
	if err = s.syncHost(r.Context(), h); err == nil {
		h, _ = s.hostFor(r, id)
	}
	h.RenewQRURL = s.renewQRURL(r.Context())
	if actor(r.Context()).Role != "admin" {
		sanitizeCustomerHost(&h)
	}
	reply(w, 200, h)
}
func (s *Server) getPowerStatus(w http.ResponseWriter, r *http.Request) {
	h, ok := s.authorizedHost(w, r)
	if !ok {
		return
	}
	v, err := s.upstream.GetStatus(r.Context(), h.IdcsmartHostID)
	if err != nil {
		s.logSync(r.Context(), h.IdcsmartHostID, "status", err.Error(), 500)
		fail(w, 502, "查询电源状态失败: "+err.Error())
		return
	}
	s.logSync(r.Context(), h.IdcsmartHostID, "status", v.Status, 200)
	reply(w, 200, v)
}
func (s *Server) getSystems(w http.ResponseWriter, r *http.Request) {
	h, ok := s.authorizedHost(w, r)
	if !ok {
		return
	}
	v, err := s.upstream.GetReinstallOS(r.Context(), h.IdcsmartHostID)
	if err != nil {
		s.logSync(r.Context(), h.IdcsmartHostID, "systems", err.Error(), 500)
		fail(w, 502, "获取重装系统列表失败: "+err.Error())
		return
	}
	reply(w, 200, v)
}

func (s *Server) execAction(w http.ResponseWriter, r *http.Request) {
	h, ok := s.authorizedHost(w, r)
	if !ok {
		return
	}
	if actor(r.Context()).Role != "admin" && s.verifyBlocked(r.Context(), h) {
		fail(w, 403, "该主机需完成实名认证后方可操作，请先完成实名认证")
		return
	}
	var in struct{ Action, OS, Port, Password, System string }
	if !decode(w, r, &in) {
		return
	}
	allowed := map[string]bool{"on": true, "off": true, "reboot": true, "hard_off": true, "hard_reboot": true, "reinstall": true, "crack_pass": true, "rescue_system": true}
	if !allowed[in.Action] {
		fail(w, 400, "不支持该操作")
		return
	}
	params := map[string]string{}
	switch in.Action {
	case "reinstall":
		if in.OS == "" {
			fail(w, 400, "请选择操作系统")
			return
		}
		params["os"] = in.OS
		if in.Port != "" {
			port, err := strconv.Atoi(in.Port)
			if err != nil || port < 1 || port > 65535 {
				fail(w, 400, "SSH 端口不正确")
				return
			}
			params["port"] = in.Port
		}
	case "crack_pass":
		if len(in.Password) < 8 || len(in.Password) > 72 {
			fail(w, 400, "新密码需为 8 到 72 个字符")
			return
		}
		params["password"] = in.Password
	case "rescue_system":
		if in.System == "" {
			fail(w, 400, "请选择救援系统")
			return
		}
		params["system"] = in.System
	}
	msg, err := s.upstream.ExecProvision(r.Context(), h.IdcsmartHostID, in.Action, params)
	status := 200
	if err != nil {
		status = 500
		msg = err.Error()
	}
	raw, _ := json.Marshal(params)
	s.db.ExecContext(r.Context(), `INSERT INTO sync_logs(idcsmart_host_id,action,params,result,status) VALUES($1,$2,$3,$4,$5)`, h.IdcsmartHostID, in.Action, string(raw), msg, status)
	if err != nil {
		fail(w, 502, msg)
		return
	}
	reply(w, 200, map[string]string{"message": msg})
}

func (s *Server) authorizedHost(w http.ResponseWriter, r *http.Request) (hostRecord, bool) {
	id, err := parseID(r)
	if err != nil {
		fail(w, 400, "主机 ID 不正确")
		return hostRecord{}, false
	}
	h, err := s.hostFor(r, id)
	if err != nil {
		fail(w, 404, "主机不存在")
		return hostRecord{}, false
	}
	return h, true
}

// All customer host endpoints route through this ownership check.
func (s *Server) hostFor(r *http.Request, id int64) (hostRecord, error) {
	p := actor(r.Context())
	q := `SELECT ` + hostColumns + ` FROM hosts h LEFT JOIN users u ON u.id=h.customer_id WHERE h.id=$1`
	args := []any{id}
	if p.Role != "admin" {
		q += ` AND h.customer_id=$2`
		args = append(args, p.ID)
	}
	return scanHost(s.db.QueryRowContext(r.Context(), q, args...))
}

func (s *Server) validCustomer(r *http.Request, id *int64) bool {
	if id == nil {
		return true
	}
	var ok bool
	err := s.db.QueryRowContext(r.Context(), `SELECT EXISTS(SELECT 1 FROM users WHERE id=$1 AND role='customer' AND status='active')`, *id).Scan(&ok)
	return err == nil && ok
}

func (s *Server) syncHost(ctx context.Context, h hostRecord) error {
	live, err := s.upstream.GetHost(ctx, h.IdcsmartHostID)
	if err != nil {
		s.logSync(ctx, h.IdcsmartHostID, "refresh", err.Error(), 500)
		return err
	}
	assigned, _ := json.Marshal(live.AssignedIPs)
	buttons := live.ModuleButtons
	if len(buttons) == 0 || string(buttons) == "null" {
		buttons = []byte("[]")
	}
	cost := parseAmount(live.Amount)
	_, err = s.db.ExecContext(ctx, `UPDATE hosts SET domain=$1,product_name=$2,ip=$3,assigned_ips=$4,os=$5,status=$6,next_due=$7,reg_date=$8,username=$9,password=$10,port=$11,billing_cycle=$12,billing_cycle_label=$13,amount=$14,cost_amount=$15,module_buttons=$16,last_synced_at=CURRENT_TIMESTAMP,updated_at=CURRENT_TIMESTAMP WHERE id=$17`, live.Domain, live.ProductName, live.IP, string(assigned), live.OS, live.Status, live.NextDue, live.RegDate, live.Username, live.Password, live.Port, live.BillingCycle, live.BillingCycle, live.Amount, cost, string(buttons), h.ID)
	if err != nil {
		return err
	}
	s.logSync(ctx, h.IdcsmartHostID, "refresh", "ok", 200)
	return nil
}
func (s *Server) logSync(ctx context.Context, hostID int64, action, result string, status int) {
	if _, err := s.db.ExecContext(ctx, `INSERT INTO sync_logs(idcsmart_host_id,action,result,status) VALUES($1,$2,$3,$4)`, hostID, action, result, status); err != nil {
		log.Printf("sync log: %v", err)
	}
}

func parseAmount(v string) float64 {
	parts := amountNumber.FindAllString(v, -1)
	if len(parts) == 0 {
		return 0
	}
	n, _ := strconv.ParseFloat(strings.ReplaceAll(parts[len(parts)-1], ",", ""), 64)
	return n
}

func validPrice(v *float64) bool {
	return v == nil || *v >= 0
}

func sanitizeCustomerHost(h *hostRecord) {
	h.CostAmount = 0
	h.ProfitAmount = 0
	h.ProfitMargin = 0
	h.Amount = ""
}
