package idcsmart

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

const userAgent = "Mozilla/5.0 (compatible; MSIE 5.01; Windows NT 5.0)"

type Client struct {
	mu                              sync.RWMutex
	loginMu                         sync.Mutex
	baseURL, account, secret, token string
	expires                         time.Time
	http                            *http.Client
	OnToken                         func(string, time.Time)
}

type Host struct {
	ID                int64           `json:"id"`
	Domain            string          `json:"domain"`
	Status            string          `json:"status"`
	StatusDescription string          `json:"status_description"`
	RegDate           int64           `json:"regdate"`
	NextDue           int64           `json:"nextduedate"`
	BillingCycle      string          `json:"billingcycle"`
	Amount            string          `json:"amount"`
	IP                string          `json:"dedicatedip"`
	AssignedIPs       []string        `json:"assignedips"`
	Username          string          `json:"username"`
	Password          string          `json:"password"`
	OS                string          `json:"os"`
	Port              int             `json:"port"`
	ProductName       string          `json:"productname"`
	ModuleButtons     json.RawMessage `json:"module_button"`
	ReinstallOS       []OS            `json:"reinstall_os"`
}

type OS struct {
	ID    string `json:"os_id"`
	Name  string `json:"name"`
	Group string `json:"group_name"`
}
type PowerStatus struct {
	Status      string `json:"status"`
	Description string `json:"des"`
}
type Funds struct {
	Credit  string          `json:"credit"`
	Minimum string          `json:"addfunds_minimum"`
	Maximum string          `json:"addfunds_maximum"`
	Gateway json.RawMessage `json:"gateway"`
}

type envelope struct {
	Status json.RawMessage `json:"status"`
	Msg    string          `json:"msg"`
	JWT    string          `json:"jwt"`
	Data   json.RawMessage `json:"data"`
}

func New(baseURL, account, secret string, insecure bool) *Client {
	c := &Client{}
	c.Configure(baseURL, account, secret, insecure)
	return c
}

func (c *Client) Configure(baseURL, account, secret string, insecure bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	baseURL = strings.TrimRight(baseURL, "/")
	if c.baseURL != baseURL || c.account != account || c.secret != secret {
		c.token, c.expires = "", time.Time{}
	}
	c.baseURL, c.account, c.secret = baseURL, account, secret
	c.http = &http.Client{Timeout: 20 * time.Second, Transport: &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: insecure}}}
}

func (c *Client) SetToken(token string, expires time.Time) {
	c.mu.Lock()
	c.token, c.expires = token, expires
	c.mu.Unlock()
}

func (c *Client) Login(ctx context.Context) error {
	c.loginMu.Lock()
	defer c.loginMu.Unlock()
	c.mu.RLock()
	if c.token != "" && time.Until(c.expires) > time.Minute {
		c.mu.RUnlock()
		return nil
	}
	base, account, secret, hc := c.baseURL, c.account, c.secret, c.http
	c.mu.RUnlock()
	if base == "" || account == "" || secret == "" {
		return errors.New("上游账号尚未配置")
	}
	form := url.Values{"username": {account}, "password": {secret}}
	raw, code, err := request(ctx, hc, http.MethodPost, base+"/zjmf_api_login", form, "")
	if err != nil {
		return err
	}
	var out envelope
	if err = json.Unmarshal(raw, &out); err != nil {
		return fmt.Errorf("解析上游登录响应: %w", err)
	}
	if code != http.StatusOK || apiStatus(out.Status) != 200 || out.JWT == "" {
		return fmt.Errorf("上游登录失败: %s", message(out.Msg, code))
	}
	expires := time.Now().Add(115 * time.Minute)
	c.mu.Lock()
	c.token, c.expires = out.JWT, expires
	cb := c.OnToken
	c.mu.Unlock()
	if cb != nil {
		cb(out.JWT, expires)
	}
	return nil
}

func (c *Client) GetHost(ctx context.Context, id int64) (Host, error) {
	var h Host
	raw, err := c.get(ctx, "/host/header?host_id="+strconv.FormatInt(id, 10)+"&source=API")
	if err != nil {
		return h, err
	}
	var out struct {
		Data struct {
			HostData      json.RawMessage `json:"host_data"`
			CloudOS       json.RawMessage `json:"cloud_os"`
			ModuleButtons json.RawMessage `json:"module_button"`
		} `json:"data"`
		Status json.RawMessage `json:"status"`
		Msg    string          `json:"msg"`
	}
	if err = json.Unmarshal(raw, &out); err != nil {
		return h, err
	}
	if apiStatus(out.Status) != 0 && apiStatus(out.Status) != 200 {
		return h, errors.New(out.Msg)
	}
	if err = decodeHost(out.Data.HostData, &h); err != nil {
		return h, fmt.Errorf("解析主机详情: %w", err)
	}
	h.ReinstallOS = decodeOS(out.Data.CloudOS)
	if len(out.Data.ModuleButtons) > 0 && !bytes.Equal(out.Data.ModuleButtons, []byte("null")) {
		h.ModuleButtons = out.Data.ModuleButtons
	}
	return h, nil
}

func (c *Client) ExecProvision(ctx context.Context, id int64, action string, params map[string]string) (string, error) {
	form := url.Values{"id": {strconv.FormatInt(id, 10)}, "func": {action}, "is_api": {"1"}}
	for k, v := range params {
		if v != "" {
			form.Set(k, v)
		}
	}
	raw, err := c.post(ctx, "/provision/default", form)
	if err != nil {
		return "", err
	}
	var out envelope
	if err = json.Unmarshal(raw, &out); err != nil {
		return "", err
	}
	if apiStatus(out.Status) != 200 {
		return "", errors.New(message(out.Msg, apiStatus(out.Status)))
	}
	return out.Msg, nil
}

func (c *Client) GetReinstallOS(ctx context.Context, id int64) ([]OS, error) {
	h, err := c.GetHost(ctx, id)
	return h.ReinstallOS, err
}

func (c *Client) GetStatus(ctx context.Context, id int64) (PowerStatus, error) {
	raw, err := c.post(ctx, "/provision/default", url.Values{"id": {strconv.FormatInt(id, 10)}, "func": {"status"}, "is_api": {"1"}})
	if err != nil {
		return PowerStatus{}, err
	}
	var out struct {
		Data   PowerStatus     `json:"data"`
		Status json.RawMessage `json:"status"`
		Msg    string          `json:"msg"`
	}
	if err = json.Unmarshal(raw, &out); err != nil {
		return PowerStatus{}, err
	}
	if apiStatus(out.Status) != 200 {
		return PowerStatus{}, errors.New(out.Msg)
	}
	return out.Data, nil
}

func (c *Client) GetFunds(ctx context.Context) (Funds, error) {
	raw, err := c.get(ctx, "/v1/funds")
	if err != nil {
		return Funds{}, err
	}
	var root map[string]json.RawMessage
	if err = json.Unmarshal(raw, &root); err != nil {
		return Funds{}, err
	}
	var values map[string]json.RawMessage
	if err = json.Unmarshal(root["data"], &values); err != nil {
		return Funds{}, err
	}
	return Funds{Credit: rawString(values["credit"]), Minimum: rawString(values["addfunds_minimum"]), Maximum: rawString(values["addfunds_maximum"]), Gateway: values["gateway"]}, nil
}

func (c *Client) GetCart(ctx context.Context) (json.RawMessage, error) {
	return c.get(ctx, "/cart/all")
}

func (c *Client) get(ctx context.Context, path string) ([]byte, error) {
	return c.do(ctx, http.MethodGet, path, nil)
}
func (c *Client) post(ctx context.Context, path string, form url.Values) ([]byte, error) {
	return c.do(ctx, http.MethodPost, path, form)
}

func (c *Client) do(ctx context.Context, method, path string, form url.Values) ([]byte, error) {
	for attempt := 0; attempt < 2; attempt++ {
		if err := c.Login(ctx); err != nil {
			return nil, err
		}
		c.mu.RLock()
		base, token, hc := c.baseURL, c.token, c.http
		c.mu.RUnlock()
		raw, code, err := request(ctx, hc, method, base+path, form, token)
		if err != nil {
			return nil, err
		}
		if (code == http.StatusUnauthorized || code == http.StatusMethodNotAllowed) && attempt == 0 {
			c.mu.Lock()
			c.token, c.expires = "", time.Time{}
			c.mu.Unlock()
			continue
		}
		if code < 200 || code >= 300 {
			return nil, fmt.Errorf("上游 HTTP %d: %s", code, strings.TrimSpace(string(raw)))
		}
		return raw, nil
	}
	return nil, errors.New("上游认证失败")
}

func request(ctx context.Context, hc *http.Client, method, endpoint string, form url.Values, token string) ([]byte, int, error) {
	var body io.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint, body)
	if err != nil {
		return nil, 0, err
	}
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	req.Header.Set("User-Agent", userAgent)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := hc.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	return raw, resp.StatusCode, err
}

func decodeHost(raw json.RawMessage, h *Host) error {
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return errors.New("响应缺少 data.host_data")
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(raw, &m); err != nil {
		return err
	}
	h.ID = rawInt64(m["id"])
	h.Domain = rawString(m["domain"])
	h.Status = rawString(m["domainstatus"])
	h.StatusDescription = rawString(m["domainstatus_desc"])
	h.RegDate = rawInt64(m["regdate"])
	h.NextDue = rawInt64(m["nextduedate"])
	h.BillingCycle = rawString(m["billingcycle_desc"])
	if h.BillingCycle == "" {
		h.BillingCycle = rawString(m["billingcycle"])
	}
	h.Amount = rawString(m["amount_desc"])
	if h.Amount == "" {
		h.Amount = rawString(m["amount"])
	}
	h.IP = rawString(m["dedicatedip"])
	h.Username = rawString(m["username"])
	h.Password = rawString(m["password"])
	h.OS = rawString(m["os"])
	h.Port = int(rawInt64(m["port"]))
	h.ProductName = rawString(m["productname"])
	h.ModuleButtons = m["module_button"]
	_ = json.Unmarshal(m["assignedips"], &h.AssignedIPs)
	if h.ID == 0 {
		h.ID = rawInt64(m["host_id"])
	}
	return nil
}

func decodeOS(raw json.RawMessage) []OS {
	var rows []map[string]json.RawMessage
	if json.Unmarshal(raw, &rows) != nil {
		return nil
	}
	out := make([]OS, 0, len(rows))
	for _, row := range rows {
		os := OS{ID: rawString(row["os_id"]), Name: rawString(row["name"]), Group: rawString(row["group_name"])}
		if os.ID == "" {
			os.ID = rawString(row["id"])
		}
		if os.Group == "" {
			os.Group = rawString(row["group"])
		}
		if os.ID != "" || os.Name != "" {
			out = append(out, os)
		}
	}
	return out
}

func rawString(raw json.RawMessage) string {
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return ""
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var n json.Number
	if json.Unmarshal(raw, &n) == nil {
		return n.String()
	}
	return strings.Trim(string(raw), `"`)
}

func rawInt64(raw json.RawMessage) int64 {
	v, _ := strconv.ParseInt(strings.Split(rawString(raw), ".")[0], 10, 64)
	return v
}
func apiStatus(raw json.RawMessage) int { v, _ := strconv.Atoi(rawString(raw)); return v }
func message(msg string, code int) string {
	if msg != "" {
		return msg
	}
	return strconv.Itoa(code)
}
