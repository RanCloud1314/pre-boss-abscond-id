package alipayverify

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

var BaseURL = "http://sm.idcsmart.cn"

const (
	userAgent   = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36"
	requestTOut = 10 * time.Second
)

type Client struct {
	http *http.Client
}

func New() *Client {
	return &Client{http: &http.Client{Timeout: requestTOut}}
}

type result struct {
	Code        int    `json:"code"`
	Msg         string `json:"msg"`
	ResultData  struct {
		CertifyID string `json:"certify_id"`
		Passed    string `json:"passed"`
	} `json:"result_data"`
}

func (c *Client) InitCertify(ctx context.Context, appID, appKey, name, idcard string) (certifyID string, err error) {
	q := url.Values{"appId": {appID}, "appKey": {appKey}, "name": {name}, "idcard": {idcard}}
	out, err := c.get(ctx, "/api/AlipayVerify", q)
	if err != nil {
		return "", err
	}
	if out.Code != 1 || out.ResultData.CertifyID == "" {
		return "", errors.New(out.Msg)
	}
	return out.ResultData.CertifyID, nil
}

func (c *Client) QueryCertifyStatus(ctx context.Context, appID, appKey, certifyID string) (passed bool, err error) {
	q := url.Values{"appId": {appID}, "appKey": {appKey}, "certify_id": {certifyID}}
	out, err := c.get(ctx, "/api/AlipayVerifyQuery", q)
	if err != nil {
		return false, err
	}
	if out.Code != 1 {
		return false, errors.New(out.Msg)
	}
	return strings.EqualFold(strings.TrimSpace(out.ResultData.Passed), "T"), nil
}

func (c *Client) CertifyURL(appID, appKey, certifyID string) string {
	return BaseURL + "/api/AlipayVerifyCert?" + url.Values{"appId": {appID}, "appKey": {appKey}, "certify_id": {certifyID}}.Encode()
}

func (c *Client) get(ctx context.Context, path string, q url.Values) (result, error) {
	var out result
	endpoint := BaseURL + path
	if len(q) > 0 {
		endpoint += "?" + q.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return out, err
	}
	req.Header.Set("User-Agent", userAgent)
	resp, err := c.http.Do(req)
	if err != nil {
		return out, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return out, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return out, fmt.Errorf("实名认证接口 HTTP %d", resp.StatusCode)
	}
	if err = json.Unmarshal(raw, &out); err != nil {
		return out, errors.New("实名认证接口返回数据格式错误")
	}
	if out.Code != 1 && out.Msg == "" {
		out.Msg = "实名认证接口返回错误"
	}
	return out, nil
}
