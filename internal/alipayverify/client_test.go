package alipayverify

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestClient(t *testing.T) {
	var gotPath string
	var gotQuery map[string]string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotQuery = map[string]string{}
		for k, v := range r.URL.Query() {
			gotQuery[k] = v[0]
		}
		var body map[string]any
		switch r.URL.Path {
		case "/api/AlipayVerify":
			body = map[string]any{"code": 1, "result_data": map[string]any{"certify_id": "CERT_123"}}
		case "/api/AlipayVerifyQuery":
			body = map[string]any{"code": 1, "result_data": map[string]any{"passed": "T"}}
		default:
			body = map[string]any{"code": 0, "msg": "未知接口"}
		}
		json.NewEncoder(w).Encode(body)
	}))
	defer srv.Close()
	old := BaseURL
	BaseURL = srv.URL
	defer func() { BaseURL = old }()

	c := New()
	ctx := context.Background()

	id, err := c.InitCertify(ctx, "APP_ID", "APP_KEY", "张三", "110101199001011234")
	if err != nil {
		t.Fatalf("InitCertify: %v", err)
	}
	if id != "CERT_123" {
		t.Fatalf("InitCertify certify_id = %q", id)
	}
	if gotPath != "/api/AlipayVerify" {
		t.Fatalf("InitCertify path = %q", gotPath)
	}
	if gotQuery["appId"] != "APP_ID" || gotQuery["appKey"] != "APP_KEY" || gotQuery["name"] != "张三" || gotQuery["idcard"] != "110101199001011234" {
		t.Fatalf("InitCertify query = %v", gotQuery)
	}

	passed, err := c.QueryCertifyStatus(ctx, "APP_ID", "APP_KEY", "CERT_123")
	if err != nil {
		t.Fatalf("QueryCertifyStatus: %v", err)
	}
	if !passed {
		t.Fatal("expected passed")
	}
	if gotPath != "/api/AlipayVerifyQuery" || gotQuery["certify_id"] != "CERT_123" {
		t.Fatalf("QueryCertifyStatus path/query = %q %v", gotPath, gotQuery)
	}

	u := c.CertifyURL("APP_ID", "APP_KEY", "CERT_123")
	if !strings.Contains(u, "/api/AlipayVerifyCert") || !strings.Contains(u, "certify_id=CERT_123") {
		t.Fatalf("CertifyURL = %q", u)
	}
}

func TestClientError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"code":0,"msg":"配置不完整"}`)
	}))
	defer srv.Close()
	old := BaseURL
	BaseURL = srv.URL
	defer func() { BaseURL = old }()

	c := New()
	if _, err := c.InitCertify(context.Background(), "", "", "", ""); err == nil || err.Error() != "配置不完整" {
		t.Fatalf("InitCertify err = %v", err)
	}
}
