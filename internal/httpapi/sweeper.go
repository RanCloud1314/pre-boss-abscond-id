package httpapi

import (
	"context"
	"database/sql"
	"strings"
	"time"
)

// StartVerifySweeper periodically force-shuts-down running machines whose owner
// has not completed the required real-name verification by their deadline.
func (s *Server) StartVerifySweeper(ctx context.Context, interval time.Duration) {
	go func() {
		if interval <= 0 {
			interval = 5 * time.Minute
		}
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				s.verifySweep(ctx)
			}
		}
	}()
}

func (s *Server) verifySweep(ctx context.Context) {
	vc := s.loadVerifyConfig(ctx)
	if !vc.Enabled {
		return
	}
	rows, err := s.db.QueryContext(ctx, `SELECT h.id,h.idcsmart_host_id,h.status,u.id,u.verify_status,u.certify_id,u.certify_deadline FROM hosts h JOIN users u ON u.id=h.customer_id WHERE h.verify_required=1 AND u.verify_status!=1`)
	if err != nil {
		logf("sweep query: %v", err)
		return
	}
	type target struct {
		id, hostID, userID int64
		status             string
		verifyStatus       int
		certifyID          string
		deadline           sql.NullTime
	}
	var candidates []target
	for rows.Next() {
		var t target
		if err = rows.Scan(&t.id, &t.hostID, &t.status, &t.userID, &t.verifyStatus, &t.certifyID, &t.deadline); err != nil {
			rows.Close()
			logf("sweep scan: %v", err)
			return
		}
		candidates = append(candidates, t)
	}
	rows.Close()
	for _, t := range candidates {
		verified, queryErr := s.syncPendingVerification(ctx, t.userID, t.verifyStatus, t.certifyID, vc)
		if verified {
			continue
		}
		if t.verifyStatus == 2 && queryErr != nil {
			logf("sweep verify query customer #%d: %v", t.userID, queryErr)
			continue
		}
		if !t.deadline.Valid || !t.deadline.Time.Before(time.Now()) || !hostPoweredOn(t.status) {
			continue
		}
		msg, err := s.upstream.ExecProvision(ctx, t.hostID, "off", nil)
		statusCode := 200
		if err != nil {
			statusCode = 500
			msg = err.Error()
			logf("force shutdown host #%d: %v", t.hostID, err)
		}
		s.db.ExecContext(ctx, `INSERT INTO sync_logs(idcsmart_host_id,action,params,result,status) VALUES($1,$2,'{}',$3,$4)`, t.hostID, "verify_shutdown", msg, statusCode)
		if err == nil {
			s.db.ExecContext(ctx, `UPDATE hosts SET status='off',updated_at=CURRENT_TIMESTAMP WHERE id=$1`, t.id)
		}
	}
}

func hostPoweredOn(status string) bool {
	s := strings.ToLower(strings.TrimSpace(status))
	return strings.Contains(s, "active") || strings.Contains(s, "on") || strings.Contains(s, "run")
}
