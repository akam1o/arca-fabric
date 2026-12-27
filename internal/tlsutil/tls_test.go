package tlsutil

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func writeCert(t *testing.T, dir, name string, tmpl, parent *x509.Certificate, key, parentKey *ecdsa.PrivateKey) (certFile, keyFile string) {
	t.Helper()
	der, err := x509.CreateCertificate(rand.Reader, tmpl, parent, &key.PublicKey, parentKey)
	if err != nil {
		t.Fatal(err)
	}
	certFile = filepath.Join(dir, name+".crt")
	keyFile = filepath.Join(dir, name+".key")
	if err := os.WriteFile(certFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o644); err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keyFile, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}), 0o600); err != nil {
		t.Fatal(err)
	}
	return certFile, keyFile
}

func makeTestPKI(t *testing.T) (dir, caCert string, serverCert, serverKey, clientCert, clientKey string) {
	t.Helper()
	dir = t.TempDir()
	now := time.Now()
	caKey, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	caTmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "test-ca"},
		NotBefore:             now.Add(-time.Hour),
		NotAfter:              now.Add(time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTmpl, caTmpl, &caKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	caCert = filepath.Join(dir, "ca.crt")
	if err := os.WriteFile(caCert, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER}), 0o644); err != nil {
		t.Fatal(err)
	}
	caX509, _ := x509.ParseCertificate(caDER)

	serverKeyECDSA, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	serverTmpl := &x509.Certificate{
		SerialNumber: big.NewInt(2),
		Subject:      pkix.Name{CommonName: "controller"},
		NotBefore:    now.Add(-time.Hour),
		NotAfter:     now.Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
		DNSNames:     []string{"localhost"},
	}
	serverCert, serverKey = writeCert(t, dir, "server", serverTmpl, caX509, serverKeyECDSA, caKey)

	clientKeyECDSA, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	clientTmpl := &x509.Certificate{
		SerialNumber: big.NewInt(3),
		Subject:      pkix.Name{CommonName: "agent-n1"},
		NotBefore:    now.Add(-time.Hour),
		NotAfter:     now.Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
	}
	clientCert, clientKey = writeCert(t, dir, "client", clientTmpl, caX509, clientKeyECDSA, caKey)
	return
}

func TestMTLSEnforcement(t *testing.T) {
	_, caCert, serverCert, serverKey, clientCert, clientKey := makeTestPKI(t)
	serverCfg, err := ServerConfig(serverCert, serverKey, caCert)
	if err != nil {
		t.Fatal(err)
	}
	if serverCfg == nil || serverCfg.ClientAuth != tls.RequireAndVerifyClientCert {
		t.Fatalf("expected mTLS server config, got %+v", serverCfg)
	}
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("ok"))
	}))
	srv.TLS = serverCfg
	srv.StartTLS()
	defer srv.Close()

	clientCfg, err := ClientConfig(caCert, clientCert, clientKey)
	if err != nil {
		t.Fatal(err)
	}
	good := &http.Client{Transport: &http.Transport{TLSClientConfig: clientCfg}}
	resp, err := good.Get(srv.URL)
	if err != nil {
		t.Fatalf("mTLS client failed: %v", err)
	}
	resp.Body.Close()

	caOnly, err := ClientConfig(caCert, "", "")
	if err != nil {
		t.Fatal(err)
	}
	bad := &http.Client{Transport: &http.Transport{TLSClientConfig: caOnly}}
	if _, err := bad.Get(srv.URL); err == nil {
		t.Fatal("client without a certificate must be rejected")
	}
}

func TestServerConfigValidation(t *testing.T) {
	if cfg, err := ServerConfig("", "", ""); err != nil || cfg != nil {
		t.Fatalf("empty config = %v, %v", cfg, err)
	}
	if _, err := ServerConfig("", "", "/nonexistent/ca.crt"); err == nil {
		t.Fatal("expected error for client CA without server cert")
	}
	if cfg, err := ClientConfig("", "", ""); err != nil || cfg != nil {
		t.Fatalf("empty client config = %v, %v", cfg, err)
	}
	if _, err := ClientConfig("", "cert", ""); err == nil {
		t.Fatal("expected error for client cert without key")
	}
}
