package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func writeTestCA(t *testing.T) string {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "test CA"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestCertPool(t *testing.T) {
	if _, err := certPool(writeTestCA(t)); err != nil {
		t.Errorf("valid CA file: %v", err)
	}

	dir := t.TempDir()
	notPEM := filepath.Join(dir, "not.pem")
	_ = os.WriteFile(notPEM, []byte("hello"), 0o600)
	tooBig := filepath.Join(dir, "big.pem")
	_ = os.WriteFile(tooBig, []byte(strings.Repeat("x", maxCAFileBytes+1)), 0o600)

	for name, path := range map[string]string{
		"missing": filepath.Join(dir, "missing.pem"),
		"not PEM": notPEM,
		"too big": tooBig,
	} {
		if _, err := certPool(path); err == nil {
			t.Errorf("%s: certPool succeeded, want error", name)
		}
	}
}

func TestCAFileAndInsecureConflict(t *testing.T) {
	o, err := parseFlags([]string{"--plex.ca-file", writeTestCA(t), "--plex.insecure-skip-verify", "--log.level", "error"})
	if err != nil {
		t.Fatal(err)
	}
	if err := run(o); err == nil || !strings.Contains(err.Error(), "cannot be used together") {
		t.Errorf("run = %v, want a conflict error", err)
	}
}
