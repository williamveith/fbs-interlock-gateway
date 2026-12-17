package updateauth

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"testing"
)

func FuzzVerifySignedUpdate(f *testing.F) {
	const sha = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	const asset = "fbs-interlock-gateway-linux-amd64"
	f.Add([]byte(sha+"  "+asset+"\n"), asset)
	f.Add([]byte(sha+" *"+asset+"\r\n"), asset)
	f.Add([]byte(sha+"  "+asset+"\n"), "fbs-interlock-gateway-linux-arm64")
	f.Add([]byte(sha+"  ../"+asset), asset)
	f.Add([]byte(sha+"  "+asset+"\n"+sha+"  other"), asset)
	f.Add([]byte(""), asset)
	f.Add([]byte("garbage"), "")

	seed := sha256.Sum256([]byte("fbs-gateway-fuzz-update-signing-test-only"))
	privateKey := ed25519.NewKeyFromSeed(seed[:])
	publicKey := privateKey.Public().(ed25519.PublicKey)

	f.Fuzz(func(t *testing.T, payload []byte, expectedAsset string) {
		if len(payload) > 8192 || len(expectedAsset) > 512 {
			t.Skip()
		}
		signature := ed25519.Sign(privateKey, payload)
		got, err := verifySignedChecksum(publicKey, payload, signature, expectedAsset)
		want, asset, parseErr := parseSignedChecksum(payload)
		shouldSucceed := parseErr == nil && asset == expectedAsset
		if shouldSucceed {
			if err != nil || got != want {
				t.Fatalf("valid signed asset was rejected or changed: got=%q err=%v want=%q", got, err, want)
			}
		} else if err == nil {
			t.Fatalf("accepted invalid/wrong-asset checksum: got=%q expectedAsset=%q signedAsset=%q parseErr=%v", got, expectedAsset, asset, parseErr)
		}

		// A single byte changed after signing must invalidate the signature,
		// regardless of whether the changed checksum remains syntactically valid.
		mutatedPayload := bytes.Clone(payload)
		if len(mutatedPayload) == 0 {
			mutatedPayload = []byte{0x01}
		} else {
			mutatedPayload[0] ^= 0x01
		}
		if got, err := verifySignedChecksum(publicKey, mutatedPayload, signature, expectedAsset); err == nil {
			t.Fatalf("accepted modified bytes with old signature: %q", got)
		}

		// Same message, corrupted detached signature: also must be rejected.
		tamperedSignature := bytes.Clone(signature)
		tamperedSignature[0] ^= 0x80
		if got, err := verifySignedChecksum(publicKey, payload, tamperedSignature, expectedAsset); err == nil {
			t.Fatalf("accepted corrupted Ed25519 signature: %q", got)
		}
	})
}
