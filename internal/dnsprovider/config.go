package dnsprovider

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/akam1o/arca-fabric/internal/dnsclient"
	"github.com/akam1o/arca-fabric/internal/tlsutil"
)

type ConfigFile struct {
	DefaultProvider string           `json:"default_provider"`
	Providers       []ProviderConfig `json:"providers"`
}

type ProviderConfig struct {
	Name         string            `json:"name"`
	Type         string            `json:"type"` // arca-dns, route53, cloudflare, gcp
	URL          string            `json:"url,omitempty"`
	ZoneID       string            `json:"zone_id,omitempty"`
	ZoneIDs      map[string]string `json:"zone_ids,omitempty"`
	ZoneCreation bool              `json:"zone_creation,omitempty"`

	// arca-dns / Cloudflare secrets.
	APIKey     string `json:"api_key,omitempty"`
	APIKeyFile string `json:"api_key_file,omitempty"`
	Token      string `json:"token,omitempty"`
	TokenFile  string `json:"token_file,omitempty"`

	// TLS for arca-dns or custom endpoints.
	TLSCAFile   string `json:"tls_ca_file,omitempty"`
	TLSCertFile string `json:"tls_cert_file,omitempty"`
	TLSKeyFile  string `json:"tls_key_file,omitempty"`

	// Route 53.
	Region          string `json:"region,omitempty"`
	AccessKeyID     string `json:"access_key_id,omitempty"`
	SecretAccessKey string `json:"secret_access_key,omitempty"`
	SessionToken    string `json:"session_token,omitempty"`
	CredentialsFile string `json:"credentials_file,omitempty"`

	// Google Cloud DNS.
	Project            string `json:"project,omitempty"`
	ServiceAccountFile string `json:"service_account_file,omitempty"`
	AccessToken        string `json:"access_token,omitempty"`
	Network            string `json:"network,omitempty"`
}

func readSecret(value, file, field string) (string, error) {
	if value != "" && file != "" {
		return "", fmt.Errorf("%s and its file variant must not both be set", field)
	}
	if file == "" {
		return value, nil
	}
	data, err := os.ReadFile(file)
	if err != nil {
		return "", fmt.Errorf("read %s file: %w", field, err)
	}
	return strings.TrimSpace(string(data)), nil
}

func LoadConfig(path string) (*ConfigFile, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var cfg ConfigFile
	if err := json.Unmarshal(data, &cfg); err != nil {
		return nil, fmt.Errorf("parse DNS provider config %s: %w", path, err)
	}
	return &cfg, nil
}

// BuildProviders constructs configured providers and returns them with the
// effective default provider name.
func BuildProviders(cfg *ConfigFile) (map[string]Provider, string, error) {
	if cfg == nil || len(cfg.Providers) == 0 {
		return nil, "", fmt.Errorf("no DNS providers configured")
	}
	out := map[string]Provider{}
	for _, pc := range cfg.Providers {
		name := strings.ToLower(strings.TrimSpace(pc.Name))
		typ := strings.ToLower(strings.TrimSpace(pc.Type))
		if name == "" || typ == "" {
			return nil, "", fmt.Errorf("DNS provider name and type are required")
		}
		if _, ok := out[name]; ok {
			return nil, "", fmt.Errorf("duplicate DNS provider %q", name)
		}
		tlsCfg, err := tlsutil.ClientConfig(pc.TLSCAFile, pc.TLSCertFile, pc.TLSKeyFile)
		if err != nil {
			return nil, "", fmt.Errorf("DNS provider %s TLS: %w", name, err)
		}
		httpClient := &http.Client{Timeout: 15 * time.Second}
		if tlsCfg != nil {
			httpClient.Transport = &http.Transport{TLSClientConfig: tlsCfg}
		}
		switch typ {
		case "arca-dns":
			apiKey, err := readSecret(pc.APIKey, pc.APIKeyFile, "api_key")
			if err != nil {
				return nil, "", fmt.Errorf("DNS provider %s: %w", name, err)
			}
			if pc.URL == "" {
				return nil, "", fmt.Errorf("DNS provider %s: url is required for arca-dns", name)
			}
			out[name] = NewArcaDNSProvider(name, dnsclient.New(pc.URL, apiKey, httpClient))
		case "route53":
			p, err := NewRoute53Provider(name, pc, httpClient)
			if err != nil {
				return nil, "", fmt.Errorf("DNS provider %s: %w", name, err)
			}
			out[name] = p
		case "cloudflare":
			token, err := readSecret(pc.Token, pc.TokenFile, "token")
			if err != nil {
				return nil, "", fmt.Errorf("DNS provider %s: %w", name, err)
			}
			if token == "" {
				token, err = readSecret(pc.APIKey, pc.APIKeyFile, "token")
				if err != nil {
					return nil, "", fmt.Errorf("DNS provider %s: %w", name, err)
				}
			}
			if token == "" {
				return nil, "", fmt.Errorf("DNS provider %s: token is required for cloudflare", name)
			}
			out[name] = NewCloudflareProvider(name, token, pc.URL, httpClient)
		case "gcp":
			p, err := NewGCPProvider(name, pc, httpClient)
			if err != nil {
				return nil, "", fmt.Errorf("DNS provider %s: %w", name, err)
			}
			out[name] = p
		default:
			return nil, "", fmt.Errorf("DNS provider %s: unsupported type %q", name, pc.Type)
		}
	}
	def := strings.ToLower(strings.TrimSpace(cfg.DefaultProvider))
	if def == "" {
		if _, ok := out["arca-dns"]; ok {
			def = "arca-dns"
		} else {
			names := make([]string, 0, len(out))
			for n := range out {
				names = append(names, n)
			}
			sort.Strings(names)
			def = names[0]
		}
	}
	if _, ok := out[def]; !ok {
		return nil, "", fmt.Errorf("default DNS provider %q is not configured", def)
	}
	return out, def, nil
}

// Capabilities returns provider capability metadata by provider name.
func CapabilitiesFor(providers map[string]Provider) map[string]Capabilities {
	out := map[string]Capabilities{}
	for name, p := range providers {
		out[name] = p.Capabilities()
	}
	return out
}
