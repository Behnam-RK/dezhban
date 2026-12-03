package update

import (
	"crypto/ed25519"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestVerifySignature(t *testing.T) {
	data := []byte("abc123  dezhban-darwin-arm64\n")

	// This test signs with a throwaway key, not ReleasePublicKey's matching
	// private half (which does not exist in this repo — see sig.go). It only
	// exercises VerifySignature's plumbing: real end-to-end coverage is the
	// release workflow's smoke test signing with the actual secret and this
	// binary verifying it.
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	sig := ed25519.Sign(priv, data)

	if !ed25519.Verify(pub, data, sig) {
		t.Fatal("sanity: stdlib self-check failed")
	}

	orig := ReleasePublicKey
	ReleasePublicKey = pub
	defer func() { ReleasePublicKey = orig }()

	if !VerifySignature(data, sig) {
		t.Error("VerifySignature rejected a valid signature")
	}
	if VerifySignature(append([]byte{}, data...), append([]byte{}, sig[:len(sig)-1]...)) {
		t.Error("VerifySignature accepted a truncated signature")
	}
	tampered := append([]byte{}, data...)
	tampered[0] ^= 0xff
	if VerifySignature(tampered, sig) {
		t.Error("VerifySignature accepted a signature over tampered data")
	}
}

// TestReleasePublicKeyDecodes pins that the embedded key is either absent
// (self-upgrade off) or a whole ed25519 key — never a truncated one.
func TestReleasePublicKeyDecodes(t *testing.T) {
	if releasePublicKeyB64 == "" {
		if ReleasePublicKey != nil || Configured() {
			t.Fatal("empty releasePublicKeyB64 must leave the updater unconfigured")
		}
		return
	}
	if len(ReleasePublicKey) != ed25519.PublicKeySize {
		t.Fatalf("ReleasePublicKey is %d bytes, want %d", len(ReleasePublicKey), ed25519.PublicKeySize)
	}
}

// TestUpstreamKeyNotTrusted pins the fork's break from upstream's release
// channel: the upstream (Behnam-RK/dezhban) signing key must never be the one
// this build verifies against, or `upgrade` could install upstream binaries
// over the fork.
func TestUpstreamKeyNotTrusted(t *testing.T) {
	const upstreamKey = "LlX8CHyqgaUM0nR3ePzQ1t8RBVWOjyocg20X1s1YN0o="
	if releasePublicKeyB64 == upstreamKey {
		t.Fatal("releasePublicKeyB64 is upstream's release key")
	}
	if strings.EqualFold(Repo, "Behnam-RK/dezhban") {
		t.Fatal("update.Repo points at upstream")
	}
}

// TestNoKeyNoNetwork pins that, with no release key configured, Check and
// Download refuse with ErrNoReleaseKey without making a single request, and
// that VerifySignature reports false instead of panicking on a nil key.
func TestNoKeyNoNetwork(t *testing.T) {
	orig := ReleasePublicKey
	ReleasePublicKey = nil
	t.Cleanup(func() { ReleasePublicKey = orig })

	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
	}))
	defer srv.Close()
	origAPI, origDL := apiLatestURL, downloadBaseURL
	apiLatestURL, downloadBaseURL = srv.URL, srv.URL
	t.Cleanup(func() { apiLatestURL, downloadBaseURL = origAPI, origDL })

	if Configured() {
		t.Fatal("Configured() with a nil key")
	}
	if _, err := Check("v0.1.0", srv.Client()); !errors.Is(err, ErrNoReleaseKey) {
		t.Errorf("Check err = %v, want ErrNoReleaseKey", err)
	}
	if _, err := Download(t.TempDir(), "0.5.0", srv.Client()); !errors.Is(err, ErrNoReleaseKey) {
		t.Errorf("Download err = %v, want ErrNoReleaseKey", err)
	}
	if VerifySignature([]byte("data"), make([]byte, ed25519.SignatureSize)) {
		t.Error("VerifySignature returned true with no key")
	}
	if n := hits.Load(); n != 0 {
		t.Errorf("%d request(s) reached the server with no release key", n)
	}
}
