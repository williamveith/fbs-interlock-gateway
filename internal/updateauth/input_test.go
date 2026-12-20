package updateauth

import (
	"crypto/ecdh"
	"crypto/rand"
	"encoding/pem"
	"path/filepath"
	"strings"
	"testing"
)

func TestVerifyInputErrors(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "missing")
	checksum := writeTestFile(t, "checksum", []byte("fixture"))
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"-unknown"}, "flag provided but not defined"},
		{[]string{"-checksum", missing, "-signature", missing, "-asset", "tool"}, "read checksum file"},
		{[]string{"-checksum", checksum, "-signature", missing, "-asset", "tool"}, "read signature file"},
	} {
		if got, err := VerifyUpdateChecksumCommand(tc.args); got != "" || err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%v: got %q, %v", tc.args, got, err)
		}
	}
}

func TestVerifyRejectsInvalidEmbeddedKeyBeforeReadingFiles(t *testing.T) {
	old := updateSigningPublicKeyPEM
	t.Cleanup(func() { updateSigningPublicKeyPEM = old })
	key, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		data []byte
		want string
	}{
		{pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: []byte("invalid")}), "parse embedded"},
		{encodePublicKeyPEM(t, key.PublicKey()), "expected Ed25519"},
	} {
		updateSigningPublicKeyPEM = tc.data
		if got, err := VerifyUpdateChecksumCommand([]string{"-checksum", "unused", "-signature", "unused", "-asset", "tool"}); got != "" || err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("want %s, got %q %v", tc.want, got, err)
		}
	}
}
