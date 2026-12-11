package shelly

import (
	"strings"
	"testing"
)

// FuzzDigestQuotedChallenge verifies valid HTTP quoted-pair handling, including
// commas, quotes and backslashes in realm, nonce and opaque. The original
// generic fuzz target verifies the resulting SHA-256 response calculation.
func FuzzDigestQuotedChallenge(f *testing.F) {
	f.Add([]byte(`shelly`), []byte(`abc123`), []byte(`xyz`))
	f.Add([]byte(`a,b`), []byte(`x"y`), []byte(`a\b`))
	f.Add([]byte(`"\,`), []byte(`"`), []byte(`\`))
	f.Add([]byte{}, []byte(`nonce`), []byte{})
	f.Add([]byte(`realm`), []byte{}, []byte{})

	f.Fuzz(func(t *testing.T, realmBytes, nonceBytes, opaqueBytes []byte) {
		if len(realmBytes) > 256 || len(nonceBytes) > 256 || len(opaqueBytes) > 256 {
			t.Skip()
		}
		// Produce printable HTTP quoted-strings for arbitrary fuzz bytes. A
		// deterministic transformation avoids wasting runs on invalid controls.
		printable := func(b []byte) string {
			out := make([]byte, len(b))
			for i, c := range b {
				out[i] = 32 + c%95
			}
			return string(out)
		}
		realm := printable(realmBytes)
		nonce := printable(nonceBytes)
		opaque := printable(opaqueBytes)
		quote := func(s string) string {
			return `"` + strings.ReplaceAll(strings.ReplaceAll(s, `\`, `\\`), `"`, `\"`) + `"`
		}
		challenge := "Digest realm=" + quote(realm) + ", nonce=" + quote(nonce) +
			", algorithm=SHA-256, qop=auth, opaque=" + quote(opaque)
		session, err := newDigestSession(challenge)
		if realm == "" || nonce == "" {
			if err == nil {
				t.Fatalf("accepted empty realm/nonce: %q", challenge)
			}
			return
		}
		if err != nil {
			t.Fatalf("valid quoted challenge rejected: %v; challenge=%q", err, challenge)
		}
		if session.realm != realm || session.nonce != nonce || session.opaque != opaque {
			t.Fatalf("escaped fields corrupted: got realm=%q nonce=%q opaque=%q; want realm=%q nonce=%q opaque=%q",
				session.realm, session.nonce, session.opaque, realm, nonce, opaque)
		}
		if session.qop != "auth" {
			t.Fatalf("qop=%q, want auth", session.qop)
		}
	})
}
