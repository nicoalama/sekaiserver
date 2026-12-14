package config

import (
	"encoding/json"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

const (
	DefaultMaxBodySizeMB = 10
	MaxMaxBodySizeMB     = 100
)

type Config struct {
	Relay       string `json:"relay"`
	URLProvider string `json:"url_provider"`
	// APIKey es la credencial legacy (compatibilidad temporal,
	// issue #15). Los agentes enrolados usan ServerToken y no deben
	// guardar la API key de cliente en disco.
	APIKey            string `json:"api_key,omitempty"`
	ServerID          string `json:"server_id,omitempty"`
	ServerToken       string `json:"server_token,omitempty"`
	LocalHost         string `json:"local_host"`
	LocalPort         int    `json:"local_port"`
	AllowExternalHost bool   `json:"allow_external_host"`
	MaxBodySizeMB     int    `json:"max_body_size_mb"`
}

// AuthKey es la credencial que presenta el agente al core en el WS:
// el server token durable si está enrolado; si no, la API key legacy.
func (c *Config) AuthKey() string {
	if c.ServerToken != "" {
		return c.ServerToken
	}
	return c.APIKey
}

// WebBase deriva la base de la web (control plane) desde URLProvider
// para canjear el enrollment token: scheme://host. Si URLProvider
// está vacío o no trae scheme, cae al dominio oficial.
func (c *Config) WebBase() string {
	raw := strings.TrimSpace(c.URLProvider)
	if raw == "" {
		return "https://sekailink.dev"
	}
	if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return "https://sekailink.dev"
	}
	return u.Scheme + "://" + u.Host
}

func DefaultConfigPath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("getting home dir: %w", err)
	}
	return filepath.Join(home, ".sekai-server", "config.json"), nil
}

func LoadFile(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("reading config: %w", err)
	}
	var cfg Config
	if err := json.Unmarshal(data, &cfg); err != nil {
		return nil, fmt.Errorf("parsing config: %w", err)
	}
	return &cfg, nil
}

func (c *Config) Save(path string) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return fmt.Errorf("creating config dir: %w", err)
	}
	// MkdirAll no ajusta permisos si el dir ya existía (p.ej. creado
	// por el instalador con 0755): la config lleva el server token.
	_ = os.Chmod(dir, 0700)
	data, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return fmt.Errorf("marshaling config: %w", err)
	}
	if err := os.WriteFile(path, data, 0600); err != nil {
		return fmt.Errorf("writing config: %w", err)
	}
	// WriteFile tampoco baja permisos de un archivo preexistente
	// (issue #16: el instalador viejo dejaba 0644).
	_ = os.Chmod(path, 0600)
	return nil
}

func (c *Config) Validate() error {
	if c.Relay == "" {
		return fmt.Errorf("relay is required")
	}
	if c.URLProvider == "" {
		return fmt.Errorf("url_provider is required")
	}
	if c.AuthKey() == "" {
		return fmt.Errorf("server_token/api_key is required (enroll with --enroll <token>, or pass --api-key)")
	}
	if c.LocalPort <= 0 || c.LocalPort > 65535 {
		return fmt.Errorf("local_port must be between 1 and 65535")
	}
	if c.LocalHost == "" {
		c.LocalHost = "localhost"
	}
	if err := c.validateLocalHost(); err != nil {
		return err
	}
	if c.MaxBodySizeMB <= 0 {
		c.MaxBodySizeMB = DefaultMaxBodySizeMB
	}
	if c.MaxBodySizeMB > MaxMaxBodySizeMB {
		return fmt.Errorf("max_body_size_mb no puede superar %d", MaxMaxBodySizeMB)
	}
	return nil
}

func isLinkLocal(ip net.IP) bool {
	if ip4 := ip.To4(); ip4 != nil {
		return ip4[0] == 169 && ip4[1] == 254
	}
	return false
}

func (c *Config) validateLocalHost() error {
	ips, err := net.LookupHost(c.LocalHost)
	if err != nil {
		if c.AllowExternalHost {
			fmt.Fprintf(os.Stderr, "WARNING: cannot resolve local_host %q: %v\n", c.LocalHost, err)
			return nil
		}
		return fmt.Errorf("resolving local_host %q: %w", c.LocalHost, err)
	}

	for _, ipStr := range ips {
		ip := net.ParseIP(ipStr)
		if ip == nil {
			continue
		}
		if ip.Equal(net.ParseIP("169.254.169.254")) {
			return fmt.Errorf("local_host cannot be cloud metadata IP (169.254.169.254)")
		}
		if isLinkLocal(ip) {
			return fmt.Errorf("local_host cannot be a link-local address (169.254.x.x)")
		}
	}

	if c.AllowExternalHost {
		for _, ipStr := range ips {
			ip := net.ParseIP(ipStr)
			if ip != nil && ip.IsPrivate() {
				fmt.Fprintf(os.Stderr, "WARNING: local_host %s (%s) is a private IP — SSRF risk if relay is compromised\n", c.LocalHost, ip.String())
			}
		}
		return nil
	}

	for _, ipStr := range ips {
		ip := net.ParseIP(ipStr)
		if ip != nil && ip.IsLoopback() {
			return nil
		}
	}
	return fmt.Errorf("local_host %q is not a loopback address (use --allow-external-host to allow)", c.LocalHost)
}

func (c *Config) ExtractCode() string {
	path := c.URLProvider
	for i := len(path) - 1; i >= 0; i-- {
		if path[i] == '/' {
			return path[i+1:]
		}
	}
	return path
}

func (c *Config) RelayHost() string {
	raw := c.Relay
	raw = strings.TrimPrefix(raw, "wss://")
	raw = strings.TrimPrefix(raw, "ws://")
	raw = strings.TrimPrefix(raw, "https://")
	raw = strings.TrimPrefix(raw, "http://")
	if idx := strings.Index(raw, "/"); idx != -1 {
		raw = raw[:idx]
	}
	// El puerto (si hay) se conserva: sin él no se puede apuntar a un
	// relay en puerto no estándar, y en IPv6 el ":" es parte del host.
	return raw
}

func (c *Config) RelayScheme() string {
	if strings.HasPrefix(c.Relay, "ws://") || strings.HasPrefix(c.Relay, "http://") {
		return "ws"
	}
	return "wss"
}

func MergeFlags(base *Config, flags map[string]string) {
	if v, ok := flags["relay"]; ok && v != "" {
		base.Relay = v
	}
	if v, ok := flags["url-provider"]; ok && v != "" {
		base.URLProvider = v
	}
	if v, ok := flags["api-key"]; ok && v != "" {
		base.APIKey = v
	}
	if v, ok := flags["server-token"]; ok && v != "" {
		base.ServerToken = v
	}
	if v, ok := flags["local-host"]; ok && v != "" {
		base.LocalHost = v
	}
	if v, ok := flags["local-port"]; ok && v != "" {
		if p, err := strconv.Atoi(v); err == nil && p > 0 && p <= 65535 {
			base.LocalPort = p
		}
	}
	if v, ok := flags["config"]; ok && v != "" {
	}
}
