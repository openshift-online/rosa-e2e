package verifiers

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/pem"
	"math/big"
	"testing"
	"time"
)

// mustGenerateTestCertPEM creates a self-signed CA certificate and returns it
// PEM-encoded, along with the SHA-256 fingerprint of its DER bytes computed
// independently of CertFingerprint.
func mustGenerateTestCertPEM(t *testing.T) (string, string) {
	t.Helper()

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generating key: %v", err)
	}
	template := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "rosa-e2e-proxy-test"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatalf("creating certificate: %v", err)
	}

	pemCert := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
	sum := sha256.Sum256(der)
	return pemCert, hex.EncodeToString(sum[:])
}

func TestCertFingerprint(t *testing.T) {
	pemCert, want := mustGenerateTestCertPEM(t)

	fp, err := CertFingerprint(pemCert)
	if err != nil {
		t.Fatalf("expected a fingerprint, got error: %v", err)
	}
	if fp != want {
		t.Errorf("fingerprint mismatch: got %s, want %s", fp, want)
	}

	// The fingerprint must be deterministic for the same bundle.
	fp2, err := CertFingerprint(pemCert)
	if err != nil || fp != fp2 {
		t.Fatalf("fingerprint must be deterministic (err=%v)", err)
	}

	// Non-PEM input must fail.
	if _, err := CertFingerprint("not PEM"); err == nil {
		t.Fatal("expected an error on non-PEM input")
	}

	// A PEM block of the wrong type must fail.
	wrongType := string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: []byte("junk")}))
	if _, err := CertFingerprint(wrongType); err == nil {
		t.Fatal("expected an error on a non-certificate PEM block")
	}
}

func TestNormalizeFingerprint(t *testing.T) {
	if got := NormalizeFingerprint("AB:CD:EF:01"); got != "abcdef01" {
		t.Errorf("NormalizeFingerprint: got %q, want abcdef01", got)
	}
	if got := NormalizeFingerprint("abcdef01"); got != "abcdef01" {
		t.Errorf("NormalizeFingerprint on normalized input: got %q", got)
	}
}
