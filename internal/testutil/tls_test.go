package testutil

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/williamveith/fbs-interlock-gateway/internal/config"
)

func TestWriteTLSConfig(t *testing.T) {
	t.Parallel()

	// Use a nonexistent nested directory to exercise directory creation.
	dir := filepath.Join(t.TempDir(), "nested", "tls")
	cfg := WriteTLSConfig(t, dir)
	want := config.ShellyTLSConfig{
		ServerCAFile:   filepath.Join(dir, "server-ca.crt"),
		ClientCertFile: filepath.Join(dir, "gateway-client.crt"),
		ClientKeyFile:  filepath.Join(dir, "gateway-client.key"),
	}
	if cfg != want {
		t.Fatalf("WriteTLSConfig() = %+v; want %+v", cfg, want)
	}
	if !cfg.Configured() {
		t.Fatal("generated TLS configuration is not configured")
	}

	assertTLSFixtureMode(t, filepath.Dir(dir), true, 0700)
	assertTLSFixtureMode(t, dir, true, 0700)
	for _, path := range []string{cfg.ServerCAFile, cfg.ClientCertFile, cfg.ClientKeyFile} {
		assertTLSFixtureMode(t, path, false, 0600)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read fixture directory: %v", err)
	}
	if len(entries) != 3 {
		t.Fatalf("fixture directory contains %d entries; want only the three TLS files", len(entries))
	}

	ca := readTLSFixtureCertificate(t, cfg.ServerCAFile)
	client := readTLSFixtureCertificate(t, cfg.ClientCertFile)
	if ca.Subject.CommonName != "Gateway Test CA" || client.Subject.CommonName != "fbs-interlock-gateway-test" {
		t.Fatalf("unexpected certificate subjects: CA=%q, client=%q", ca.Subject.CommonName, client.Subject.CommonName)
	}

	if !ca.BasicConstraintsValid || !ca.IsCA {
		t.Fatal("generated CA certificate is not a valid CA")
	}
	if ca.KeyUsage&x509.KeyUsageCertSign == 0 {
		t.Fatal("generated CA certificate lacks certificate-signing usage")
	}
	if err := ca.CheckSignatureFrom(ca); err != nil {
		t.Fatalf("CA is not self-signed: %v", err)
	}
	if client.IsCA {
		t.Fatal("client certificate must not be a CA")
	}
	if client.KeyUsage&x509.KeyUsageDigitalSignature == 0 {
		t.Fatal("client certificate lacks digital-signature usage")
	}
	if len(client.ExtKeyUsage) != 1 || client.ExtKeyUsage[0] != x509.ExtKeyUsageClientAuth {
		t.Fatalf("client extended key usage = %v; want client authentication only", client.ExtKeyUsage)
	}
	if ca.SerialNumber.Cmp(client.SerialNumber) == 0 {
		t.Fatal("CA and client certificates have the same serial number")
	}

	now := time.Now()
	for _, fixture := range []struct {
		name string
		cert *x509.Certificate
	}{
		{"CA", ca},
		{"client", client},
	} {
		if now.Before(fixture.cert.NotBefore) || !now.Before(fixture.cert.NotAfter) {
			t.Errorf("%s certificate is not currently valid: %v to %v", fixture.name, fixture.cert.NotBefore, fixture.cert.NotAfter)
		}
		if got := fixture.cert.NotAfter.Sub(fixture.cert.NotBefore); got != 61*time.Minute {
			t.Errorf("%s certificate validity duration = %v; want 61m", fixture.name, got)
		}
	}

	caKey := assertTLSFixtureP256(t, ca)
	clientPublicKey := assertTLSFixtureP256(t, client)
	if caKey.Equal(clientPublicKey) {
		t.Fatal("CA and client unexpectedly share the same public key")
	}

	roots := x509.NewCertPool()
	roots.AddCert(ca)
	chains, err := client.Verify(x509.VerifyOptions{
		Roots:       roots,
		CurrentTime: now,
		KeyUsages:   []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
	})
	if err != nil {
		t.Fatalf("verify generated client certificate: %v", err)
	}
	if len(chains) != 1 || len(chains[0]) != 2 || !chains[0][0].Equal(client) || !chains[0][1].Equal(ca) {
		t.Fatal("client certificate does not verify directly to the generated CA")
	}
	if _, err := client.Verify(x509.VerifyOptions{
		Roots:       roots,
		CurrentTime: now,
		KeyUsages:   []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}); err == nil {
		t.Fatal("client-only certificate unexpectedly verifies for server authentication")
	}

	// Verify both the private key encoding and the actual TLS loader behavior.
	keyDER := readTLSFixturePEM(t, cfg.ClientKeyFile, "EC PRIVATE KEY")
	key, err := x509.ParseECPrivateKey(keyDER)
	if err != nil {
		t.Fatalf("parse generated private key: %v", err)
	}
	if !clientPublicKey.Equal(&key.PublicKey) {
		t.Fatal("generated private key does not match the client certificate")
	}
	pair, err := tls.LoadX509KeyPair(cfg.ClientCertFile, cfg.ClientKeyFile)
	if err != nil {
		t.Fatalf("load generated TLS identity: %v", err)
	}
	if len(pair.Certificate) != 1 || !bytes.Equal(pair.Certificate[0], client.Raw) {
		t.Fatal("loaded TLS identity does not contain the generated client certificate")
	}
}

func TestWriteTLSConfigIndependentFixtures(t *testing.T) {
	t.Parallel()

	// Both directories already exist; WriteTLSConfig must also support this.
	first := WriteTLSConfig(t, t.TempDir())
	second := WriteTLSConfig(t, t.TempDir())
	firstCA := readTLSFixtureCertificate(t, first.ServerCAFile)
	secondCA := readTLSFixtureCertificate(t, second.ServerCAFile)
	firstClient := readTLSFixtureCertificate(t, first.ClientCertFile)
	secondClient := readTLSFixtureCertificate(t, second.ClientCertFile)

	if firstCA.Equal(secondCA) || assertTLSFixtureP256(t, firstCA).Equal(assertTLSFixtureP256(t, secondCA)) {
		t.Fatal("separate fixtures unexpectedly reuse the same CA identity")
	}
	if firstClient.Equal(secondClient) || assertTLSFixtureP256(t, firstClient).Equal(assertTLSFixtureP256(t, secondClient)) {
		t.Fatal("separate fixtures unexpectedly reuse the same client identity")
	}

	for _, pair := range []struct {
		name   string
		client *x509.Certificate
		ca     *x509.Certificate
	}{
		{"first-client-second-CA", firstClient, secondCA},
		{"second-client-first-CA", secondClient, firstCA},
	} {
		t.Run(pair.name, func(t *testing.T) {
			roots := x509.NewCertPool()
			roots.AddCert(pair.ca)
			_, err := pair.client.Verify(x509.VerifyOptions{
				Roots:     roots,
				KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
			})
			var unknown x509.UnknownAuthorityError
			if !errors.As(err, &unknown) {
				t.Fatalf("cross-fixture verification error = %v; want unknown authority", err)
			}
		})
	}

	if _, err := tls.LoadX509KeyPair(first.ClientCertFile, second.ClientKeyFile); err == nil {
		t.Fatal("TLS loader accepted a mismatched certificate and private key")
	}
}

func TestWriteGatewayTestFile(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "fixture.bin")
	for _, data := range [][]byte{
		{0x00, 0xff, '\n', 'a'},
		{'b'},
		{},
	} {
		writeGatewayTestFile(t, path, data)
		got, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read test file: %v", err)
		}
		if !bytes.Equal(got, data) {
			t.Fatalf("file contents = %x; want %x", got, data)
		}
		assertTLSFixtureMode(t, path, false, 0600)
	}
}

func TestWriteTLSConfigFilesystemFailure(t *testing.T) {
	// Fatal/Fatalf terminate the calling test goroutine. Run each deliberate
	// failure in a child test process so the outer test can verify it failed.
	const failureEnv = "FBS_TESTUTIL_TLS_FAILURE_CASE"
	const pathEnv = "FBS_TESTUTIL_TLS_FAILURE_PATH"
	if failure := os.Getenv(failureEnv); failure != "" {
		path := os.Getenv(pathEnv)
		switch failure {
		case "mkdir", "write":
			WriteTLSConfig(t, path)
		default:
			t.Fatalf("unknown failure case %q", failure)
		}
		// A successful return here should produce exit status zero, which the
		// parent rejects.
		return
	}

	for _, failure := range []string{"mkdir", "write"} {
		t.Run(failure, func(t *testing.T) {
			dir := t.TempDir()
			var want string
			switch failure {
			case "mkdir":
				// A regular file cannot be used as a directory.
				dir = filepath.Join(dir, "not-a-directory")
				if err := os.WriteFile(dir, []byte("file"), 0600); err != nil {
					t.Fatal(err)
				}
				want = "not-a-directory"
			case "write":
				// A directory at the certificate path cannot be overwritten
				// by os.WriteFile, even when the test runs as root.
				if err := os.Mkdir(filepath.Join(dir, "server-ca.crt"), 0700); err != nil {
					t.Fatal(err)
				}
				want = "write " + filepath.Join(dir, "server-ca.crt") + ":"
			}

			cmd := exec.Command(os.Args[0], "-test.run=^TestWriteTLSConfigFilesystemFailure$", "-test.v")
			cmd.Env = append(os.Environ(), failureEnv+"="+failure, pathEnv+"="+dir)
			output, err := cmd.CombinedOutput()
			var exitErr *exec.ExitError
			if !errors.As(err, &exitErr) || exitErr.ExitCode() != 1 {
				t.Fatalf("child exit error = %v; want test failure (exit 1)\n%s", err, output)
			}
			if !strings.Contains(string(output), "--- FAIL: TestWriteTLSConfigFilesystemFailure") || !strings.Contains(string(output), want) {
				t.Fatalf("child did not report the expected filesystem failure:\n%s", output)
			}
		})
	}
}

func readTLSFixturePEM(t *testing.T, path, wantType string) []byte {
	t.Helper()

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read PEM file %s: %v", path, err)
	}
	block, rest := pem.Decode(data)
	if block == nil {
		t.Fatalf("%s contains no PEM block", path)
	}
	if !bytes.HasPrefix(data, []byte("-----BEGIN "+wantType+"-----\n")) ||
		block.Type != wantType || len(block.Headers) != 0 || len(bytes.TrimSpace(rest)) != 0 {
		t.Fatalf("%s does not contain exactly one %s PEM block", path, wantType)
	}
	return block.Bytes
}

func readTLSFixtureCertificate(t *testing.T, path string) *x509.Certificate {
	t.Helper()

	cert, err := x509.ParseCertificate(readTLSFixturePEM(t, path, "CERTIFICATE"))
	if err != nil {
		t.Fatalf("parse certificate %s: %v", path, err)
	}
	return cert
}

func assertTLSFixtureP256(t *testing.T, cert *x509.Certificate) *ecdsa.PublicKey {
	t.Helper()

	key, ok := cert.PublicKey.(*ecdsa.PublicKey)
	if !ok || key.Curve != elliptic.P256() {
		t.Fatalf("certificate %q does not use an ECDSA P-256 public key", cert.Subject.CommonName)
	}
	return key
}

func assertTLSFixtureMode(t *testing.T, path string, wantDir bool, wantMode os.FileMode) {
	t.Helper()

	info, err := os.Lstat(path)
	if err != nil {
		t.Fatalf("stat %s: %v", path, err)
	}
	if wantDir && !info.IsDir() || !wantDir && !info.Mode().IsRegular() {
		t.Fatalf("%s has unexpected file type: %v", path, info.Mode())
	}
	// Windows does not implement POSIX owner/group/other permission bits.
	if runtime.GOOS != "windows" && info.Mode().Perm() != wantMode {
		t.Errorf("%s permissions = %04o; want %04o", path, info.Mode().Perm(), wantMode)
	}
}
