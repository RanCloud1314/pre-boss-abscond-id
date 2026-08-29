package config

import (
	"bufio"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

const DefaultSecret = "change-me-in-production"

type Config struct {
	Env             string
	Addr            string
	AdminPath       string
	JWTSecret       string
	Database        Database
	UpstreamBaseURL string
	UpstreamAccount string
	UpstreamSecret  string
	InsecureTLS     bool
}

type Database struct {
	Driver string
	DSN    string
}

func DefaultPath() string {
	if v := os.Getenv("MINIIDC_CONFIG"); v != "" {
		return v
	}
	return "miniidc.yaml"
}

func Default() (Config, error) {
	secret, err := randomSecret(32)
	if err != nil {
		return Config{}, err
	}
	return Config{
		Env:             "development",
		Addr:            ":8080",
		AdminPath:       "admin",
		JWTSecret:       secret,
		Database:        Database{Driver: "sqlite", DSN: "data/miniidc.db"},
		UpstreamBaseURL: "https://www.idcsmart.com",
	}, nil
}

func Load(path string) (Config, error) {
	if path == "" {
		path = DefaultPath()
	}
	f, err := os.Open(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return Config{}, fmt.Errorf("配置文件不存在，请先运行 ./miniidc config 生成 %s", path)
		}
		return Config{}, err
	}
	defer f.Close()

	cfg := Config{}
	section := ""
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := strings.TrimSpace(strings.SplitN(scanner.Text(), "#", 2)[0])
		if line == "" {
			continue
		}
		if strings.HasSuffix(line, ":") {
			section = strings.TrimSuffix(line, ":")
			continue
		}
		key, value, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		key, value = strings.TrimSpace(key), clean(strings.TrimSpace(value))
		switch section + "." + key {
		case ".env":
			cfg.Env = value
		case ".addr":
			cfg.Addr = value
		case ".admin_path":
			cfg.AdminPath = strings.Trim(value, "/")
		case ".jwt_secret":
			cfg.JWTSecret = value
		case "database.driver":
			cfg.Database.Driver = strings.ToLower(value)
		case "database.dsn":
			cfg.Database.DSN = value
		case "upstream.base_url":
			cfg.UpstreamBaseURL = strings.TrimRight(value, "/")
		case "upstream.account":
			cfg.UpstreamAccount = value
		case "upstream.secret":
			cfg.UpstreamSecret = value
		case "upstream.insecure_tls":
			cfg.InsecureTLS, _ = strconv.ParseBool(value)
		}
	}
	if err := scanner.Err(); err != nil {
		return Config{}, err
	}
	if cfg.Env == "" {
		cfg.Env = "development"
	}
	if cfg.Addr == "" {
		cfg.Addr = ":8080"
	}
	if cfg.AdminPath == "" {
		cfg.AdminPath = "admin"
	}
	if !safeSegment(cfg.AdminPath) {
		return Config{}, errors.New("admin_path 只能包含字母、数字、下划线和横线")
	}
	if cfg.Database.Driver == "" {
		cfg.Database.Driver = "sqlite"
	}
	if cfg.Database.DSN == "" {
		cfg.Database.DSN = "data/miniidc.db"
	}
	if cfg.UpstreamBaseURL == "" {
		cfg.UpstreamBaseURL = "https://www.idcsmart.com"
	}
	if strings.EqualFold(cfg.Env, "production") && (cfg.JWTSecret == "" || cfg.JWTSecret == DefaultSecret) {
		return Config{}, errors.New("生产环境必须在 miniidc.yaml 中填写 jwt_secret")
	}
	if cfg.JWTSecret == "" {
		return Config{}, errors.New("jwt_secret 不能为空")
	}
	return cfg, nil
}

func WriteDefault(path string) error {
	if path == "" {
		path = DefaultPath()
	}
	if _, err := os.Stat(path); err == nil {
		return fmt.Errorf("%s 已存在，未覆盖", path)
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	cfg, err := Default()
	if err != nil {
		return err
	}
	if dir := filepath.Dir(path); dir != "." && dir != "" {
		if err := os.MkdirAll(dir, 0755); err != nil {
			return err
		}
	}
	content := fmt.Sprintf("env: development\naddr: \":8080\"\nadmin_path: \"admin\"\njwt_secret: \"%s\"\ndatabase:\n  driver: sqlite\n  dsn: \"data/miniidc.db\"\nupstream:\n  base_url: \"https://www.idcsmart.com\"\n  account: \"\"\n  secret: \"\"\n  insecure_tls: false\n", cfg.JWTSecret)
	return os.WriteFile(path, []byte(content), 0600)
}

func randomSecret(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

func clean(v string) string {
	v = strings.TrimSpace(v)
	if len(v) >= 2 {
		if (v[0] == '"' && v[len(v)-1] == '"') || (v[0] == '\'' && v[len(v)-1] == '\'') {
			return v[1 : len(v)-1]
		}
	}
	return v
}

func safeSegment(v string) bool {
	if len(v) == 0 || len(v) > 64 {
		return false
	}
	for _, r := range v {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' || r == '-' {
			continue
		}
		return false
	}
	return true
}
