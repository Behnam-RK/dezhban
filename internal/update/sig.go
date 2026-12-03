// Package update implements `dezhban upgrade`: checking GitHub for a newer
// release, downloading and verifying it, and — on macOS only — applying the
// signed .pkg and restarting into it. See docs/usage/upgrade.md for the full design;
// the short version:
//
//   - The check runs in the GUI, in user context, never in the root daemon.
//     The daemon's egress stays geo-providers-only; the updater never gets its
//     own firewall pass (see CLAUDE.md's invariants).
//   - Applying the .pkg is a zero-gap operation — the running daemon keeps
//     enforcing from its old inode while the new files land. Only the restart
//     that activates the new binary opens a window, and that window is
//     disclosed and gated, never silently taken.
//   - Signing protects that restart: an update replaces a root-owned
//     LaunchDaemon binary, so "download whatever the CDN served" is not
//     acceptable. See ReleasePublicKey below.
package update

import (
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"fmt"
)

// releasePublicKeyB64 is the base64 standard-encoding of the ed25519 public key
// whose matching private key signs SHA256SUMS in the release workflow (see
// .github/workflows/release.yml, "Sign checksums"). This is a public key: it is
// meant to be embedded in the binary. The private half lives only as a GitHub
// Actions secret (RELEASE_SIGNING_KEY) and is never in this repository.
//
// Deliberately NOT cosign/sigstore: verifying a keyless Sigstore bundle needs
// sigstore-go, which drags in go-containerregistry, protobuf, and friends —
// tens of extra modules in a binary that runs as a root daemon, against the
// "dependency-light standalone binary" convention in CLAUDE.md. ed25519
// verification is ~20 lines of stdlib crypto/ed25519 and adds nothing.
//
// EMPTY IN THIS FORK, on purpose. The key that used to be here was upstream's
// (Behnam-RK/dezhban), so keeping it would let `upgrade` verify and install
// upstream's releases over this fork. Until the fork has its own key (generate
// one with tools/relsign, keep the private half as the release workflow's
// secret, paste the public half here), every network path of `upgrade` refuses
// with ErrNoReleaseKey before making any request — see Configured.
const releasePublicKeyB64 = ""

// ReleasePublicKey is the parsed form of releasePublicKeyB64, computed once.
// nil while no release key is configured.
var ReleasePublicKey = mustDecodePublicKey(releasePublicKeyB64)

// ErrNoReleaseKey is returned by Check and Download, before any network
// request, while this build carries no release signing key.
var ErrNoReleaseKey = errors.New("self-upgrade is disabled in this build: no release signing key is configured for this fork, so no release could be verified (see docs/usage/upgrade.md)")

// Configured reports whether this build carries a usable release public key.
// Without one nothing can be verified, so nothing may be checked for or
// fetched: an unverifiable update path is not a degraded mode, it is off.
func Configured() bool {
	return len(ReleasePublicKey) == ed25519.PublicKeySize
}

// mustDecodePublicKey parses b64. An empty string means "no key configured"
// and yields nil; anything else must be a valid key, or the binary refuses to
// start — a typo in the embedded key must never ship silently.
func mustDecodePublicKey(b64 string) ed25519.PublicKey {
	if b64 == "" {
		return nil
	}
	raw, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		panic("update: releasePublicKeyB64 does not decode: " + err.Error())
	}
	if len(raw) != ed25519.PublicKeySize {
		panic(fmt.Sprintf("update: releasePublicKeyB64 decodes to %d bytes, want %d", len(raw), ed25519.PublicKeySize))
	}
	return ed25519.PublicKey(raw)
}

// VerifySignature reports whether sig is a valid ed25519 signature over data
// under ReleasePublicKey. data is normally the raw bytes of a release's
// SHA256SUMS file; sig is the raw (not base64) signature bytes from
// SHA256SUMS.sig.
// It is false whenever no key is configured (ed25519.Verify would panic on a
// nil key, and "no key" must read as "not verified", never as a crash).
func VerifySignature(data, sig []byte) bool {
	if !Configured() {
		return false
	}
	return ed25519.Verify(ReleasePublicKey, data, sig)
}
