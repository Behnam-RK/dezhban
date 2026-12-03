// dezhban upgrade: check/download/apply against a GitHub release. See
// docs/usage/upgrade.md and internal/update for the design; this file is the CLI
// orchestration layer — root-gating, staging paths, the installer(8) call,
// and the stash/activate/health-check/rollback sequence around it. The
// verification, gate, and file-shuffling logic itself lives in
// internal/update, where it can be unit-tested without root or a real
// service.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/behnam-rk/dezhban/internal/logging"
	"github.com/behnam-rk/dezhban/internal/render"
	"github.com/behnam-rk/dezhban/internal/state"
	"github.com/behnam-rk/dezhban/internal/update"
)

const upgradeUsage = `usage: dezhban upgrade <subcommand>

  check         Ask GitHub for the latest release and report if one is newer (no root)
  download      Fetch and verify the latest .pkg, staged for apply (root — see below)
  apply         Install the staged .pkg and, unless --no-activate, restart into it (root)
  can-activate  Report whether a restart could activate right now (no root)

download needs root too, not just apply: its staging directory is root-owned
on purpose. A writable-by-anyone staging area would let a local user swap the
verified .pkg for something else before apply installs it — exactly the
tampering window signature verification exists to close.

Self-apply is macOS only (Linux/Windows package managers own their own
upgrade path — this repo does not reimplement apt/dnf/winget). "upgrade check"
still works everywhere and is what the GUI polls in user context; the root
background service itself never makes this call (see CLAUDE.md's invariants).

Applying is two separate steps on purpose (docs/usage/upgrade.md): running the
.pkg's installer opens no gap at all — what is running keeps enforcing on
its OLD inode while the new files land. Only ACTIVATING (the restart that
actually runs the new binary) is the exposure, and it is gated: refused
unless dezhban is in a healthy "guard" or "standby" posture, never during
FULL BLOCK or an open switch window — re-checked at the instant of restart,
not at download time. --no-activate applies without restarting; activate
later with "sudo dezhban restart".`

func cmdUpgrade(args []string) int {
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, upgradeUsage)
		return 2
	}
	sub, rest := args[0], args[1:]
	// No release key, no updater. Refused here, before root and before any
	// network, so neither the CLI nor the GUI's `upgrade check --json` poll
	// contacts anything. apply is included even though it only reads the
	// staging directory: a .pkg staged by an older build was verified against
	// a key this build no longer trusts (upstream's), and must not be installed
	// on the strength of that. can-activate is local-only and stays available
	// for scripts/install.sh.
	switch sub {
	case "check", "download", "apply":
		if !update.Configured() {
			fmt.Fprintf(os.Stderr, "upgrade %s: %v\n", sub, update.ErrNoReleaseKey)
			return 1
		}
	}
	switch sub {
	case "check":
		return cmdUpgradeCheck(rest)
	case "download":
		return cmdUpgradeDownload(rest)
	case "apply":
		return cmdUpgradeApply(rest)
	case "can-activate":
		return cmdUpgradeCanActivate(rest)
	case "help", "-h", "--help":
		fmt.Println(upgradeUsage)
		return 0
	default:
		fmt.Fprintf(os.Stderr, "unknown upgrade subcommand %q\n\n%s\n", sub, upgradeUsage)
		return 2
	}
}

// upgradeStageDir holds the downloaded, verified .pkg awaiting apply.
// upgradeStashDir holds the pre-upgrade binary/app for rollback. Both live
// under the daemon's own state directory: machine-derived, safe-to-discard
// operational data, same classification learned.json already has.
func upgradeStageDir() string { return filepath.Join(stateDir(), "upgrade-stage") }
func upgradeStashDir() string { return filepath.Join(stateDir(), update.StashDirName) }

func cmdUpgradeCheck(args []string) int {
	fs := flag.NewFlagSet("upgrade check", flag.ExitOnError)
	jsonOut := fs.Bool("json", false, "print machine-readable JSON")
	_ = fs.Parse(args)

	client := &http.Client{Timeout: 10 * time.Second}
	res, err := update.Check(buildStamp.Version, client)
	if err != nil {
		fmt.Fprintln(os.Stderr, "upgrade check:", err)
		return 1
	}

	if *jsonOut {
		data, _ := json.MarshalIndent(res, "", "  ")
		fmt.Println(string(data))
		return 0
	}

	if res.Current == "" {
		fmt.Printf("running a dev build (%s) — not comparable to a release; latest is v%s\n", buildStamp.Version, res.Latest)
		return 0
	}
	if !res.Available {
		fmt.Printf("up to date (v%s)\n", res.Current)
		return 0
	}
	fmt.Printf("update available: v%s -> v%s\n", res.Current, res.Latest)
	fmt.Printf("  %s\n", res.URL)
	if runtime.GOOS == "darwin" {
		fmt.Println("  sudo dezhban upgrade download && sudo dezhban upgrade apply")
	} else {
		fmt.Println("  self-upgrade isn't available on this OS — see docs/usage/upgrade.md for the update path")
	}
	return 0
}

// cmdUpgradeCanActivate wraps update.CanActivate for callers outside the Go
// process — namely scripts/install.sh, whose upgrade path used to restart a
// running daemon unconditionally, including from FULL BLOCK, which ADR-0007
// says a restart must never do. It reads the daemon's own state snapshot, so
// it needs no root — same posture cmdUpgradeApply's activation step already
// gates on, just exposed as its own read-only check.
func cmdUpgradeCanActivate(args []string) int {
	fs := flag.NewFlagSet("upgrade can-activate", flag.ExitOnError)
	jsonOut := fs.Bool("json", false, "print machine-readable JSON")
	_ = fs.Parse(args)

	res := update.CanActivate(defaultStatePath())

	if *jsonOut {
		data, _ := json.MarshalIndent(res, "", "  ")
		fmt.Println(string(data))
	} else if res.OK {
		fmt.Printf("ok — a restart could activate now (posture: %s)\n", res.Posture)
	} else {
		fmt.Printf("refused: %s\n", res.Reason)
	}
	if !res.OK {
		return 1
	}
	return 0
}

func cmdUpgradeDownload(args []string) int {
	fs := flag.NewFlagSet("upgrade download", flag.ExitOnError)
	versionFlag := fs.String("version", "", "exact version to fetch (default: latest)")
	_ = fs.Parse(args)

	if runtime.GOOS != "darwin" {
		fmt.Fprintln(os.Stderr, "upgrade download: self-upgrade is macOS-only — see docs/usage/upgrade.md")
		return 1
	}
	// Root, not just "download": the staging directory lives under
	// /var/db/dezhban (root-owned, 0755 — see state.DirMode), and it has to.
	// A world-writable staging area would let any local user swap the
	// verified .pkg for something else between download and apply — a real
	// TOCTOU hole that would undermine the whole point of verifying it here.
	if !requireRoot("upgrade download") {
		return 1
	}

	client := &http.Client{Timeout: 60 * time.Second}
	version := *versionFlag
	if version == "" {
		res, err := update.Check(buildStamp.Version, client)
		if err != nil {
			fmt.Fprintln(os.Stderr, "upgrade download:", err)
			return 1
		}
		if !res.Available {
			fmt.Println("already up to date — nothing to download")
			return 0
		}
		version = res.Latest
	}

	stageDir := upgradeStageDir()
	if err := os.RemoveAll(stageDir); err != nil {
		fmt.Fprintln(os.Stderr, "upgrade download:", err)
		return 1
	}
	if err := os.MkdirAll(stageDir, 0o755); err != nil {
		fmt.Fprintln(os.Stderr, "upgrade download:", err)
		return 1
	}

	fmt.Printf("downloading v%s...\n", version)
	pkgPath, err := update.Download(stageDir, version, client)
	if err != nil {
		fmt.Fprintln(os.Stderr, "upgrade download:", err)
		_ = os.RemoveAll(stageDir)
		return 1
	}
	fmt.Printf("verified and staged: %s\n", pkgPath)
	fmt.Println("run: sudo dezhban upgrade apply")
	return 0
}

func cmdUpgradeApply(args []string) int {
	fs := flag.NewFlagSet("upgrade apply", flag.ExitOnError)
	noActivate := fs.Bool("no-activate", false, "install the payload but don't restart into it")
	_ = fs.Parse(args)

	if runtime.GOOS != "darwin" {
		fmt.Fprintln(os.Stderr, "upgrade apply: self-upgrade is macOS-only — see docs/usage/upgrade.md")
		return 1
	}
	if !requireRoot("upgrade apply") {
		return 1
	}

	stageDir := upgradeStageDir()
	pkgPath, err := stagedPkg(stageDir)
	if err != nil {
		fmt.Fprintln(os.Stderr, "upgrade apply:", err)
		return 1
	}

	stashDir := upgradeStashDir()
	// A stash outliving its upgrade is expected, not just possible. Both
	// DEFERRED paths below (--no-activate, and a gate that refused to
	// activate) finish successfully with the stash still on disk on purpose —
	// activation hasn't happened, so the rollback copy is still live. The
	// operator's documented next step there is `sudo dezhban restart`, which
	// has no idea the stash exists and never clears it. Same wedge on a THIRD
	// door: rollback() now clears its own stash on full success, but an older
	// stash from before that fix, or one left by some other interruption,
	// lands here too.
	//
	// So before refusing outright, ask the evidence rather than assume the
	// scary case: compare the stashed binary's version against the version
	// actually RUNNING, and classify. If the stash is older than what's
	// running, some activation already landed since it was made — it has
	// served its purpose and clearing it is safe. Anything else (equal —
	// activation is still pending; unreadable or newer) still refuses:
	// guessing wrong here would discard the one rollback copy a genuinely
	// interrupted upgrade still depends on.
	//
	// "Running" is deliberately NOT the version of /usr/local/bin/dezhban.
	// That file is the version most recently INSTALLED, which is a different
	// fact and the exact one this comparison must not confuse: phase 1 lands
	// the new binary on disk while the daemon keeps enforcing on its old
	// inode. So after every deferred activation, disk already reads NEW while
	// the running daemon is still OLD — asking disk would classify the very
	// stash this guard exists to protect as obsolete and delete the last
	// known-good copy. Only the daemon knows what it is executing, and it
	// publishes it: state.Snapshot.Version (see runningVersion).
	if update.HasStash(stashDir) {
		verdict := update.ClassifyStash(
			execVersion(filepath.Join(stashDir, "dezhban")),
			runningVersion(),
		)
		switch verdict {
		case update.StashPending:
			fmt.Fprintln(os.Stderr, "upgrade apply: a previous upgrade is applied but NOT yet activated — its rollback stash is")
			fmt.Fprintln(os.Stderr, "               still live at", stashDir)
			fmt.Fprintln(os.Stderr, "               the running version is still the stashed one, so that stash is the only copy")
			fmt.Fprintln(os.Stderr, "               of it. finish that upgrade first — activate it with:")
			fmt.Fprintln(os.Stderr, "                 sudo dezhban restart")
			fmt.Fprintln(os.Stderr, "               once the new version is running, this command clears the stash for you.")
			fmt.Fprintln(os.Stderr, "               to abandon it instead, see docs/usage/upgrade.md for restoring from it by hand.")
			return 1
		case update.StashUnknown:
			fmt.Fprintln(os.Stderr, "upgrade apply: a rollback stash from a previous upgrade is present at", stashDir)
			fmt.Fprintln(os.Stderr, "               refusing, because it could not be compared against the running version — the")
			fmt.Fprintln(os.Stderr, "               dezhban may be stopped, too old to report one, or either side may be a dev build.")
			fmt.Fprintln(os.Stderr, "               start dezhban ('sudo dezhban start') and retry, or resolve it by hand:")
			fmt.Fprintln(os.Stderr, "               confirm which version is running ('dezhban status'), and if it is the one you")
			fmt.Fprintln(os.Stderr, "               want, discard the stash and retry:")
			fmt.Fprintln(os.Stderr, "                 sudo rm -rf", stashDir)
			fmt.Fprintln(os.Stderr, "               otherwise see docs/usage/upgrade.md for restoring from it by hand.")
			return 1
		}
		fmt.Println("a rollback stash from a previous upgrade is present but obsolete — the running version is already")
		fmt.Println("newer than what it holds, so that upgrade activated. clearing it before continuing.")
		if err := update.ClearStash(stashDir); err != nil {
			fmt.Fprintln(os.Stderr, "upgrade apply: could not clear the obsolete stash:", err)
			return 1
		}
	}

	// Stash the CURRENT binary/app BEFORE installer runs — this has to happen
	// first, or there is nothing left to stash once the .pkg has overwritten
	// them.
	fmt.Println("stashing the current version for rollback...")
	if err := update.StashFile(stashDir, "/usr/local/bin/dezhban"); err != nil {
		fmt.Fprintln(os.Stderr, "upgrade apply: could not stash the current binary:", err)
		_ = update.ClearStash(stashDir)
		return 1
	}
	if err := update.StashDir(stashDir, "/Applications/Dezhban.app"); err != nil {
		fmt.Fprintln(os.Stderr, "upgrade apply: could not stash the current app:", err)
		_ = update.ClearStash(stashDir)
		return 1
	}

	// Phase 1: apply. Zero enforcement gap — installer(8) does not stop the
	// daemon, and replacing /usr/local/bin/dezhban on Unix leaves the running
	// process on its OLD inode. It keeps enforcing with the code it already
	// has loaded; only the files on disk change.
	fmt.Println("installing", pkgPath, "...")
	if out, err := exec.Command("installer", "-pkg", pkgPath, "-target", "/").CombinedOutput(); err != nil {
		fmt.Fprintln(os.Stderr, "upgrade apply: installer failed:", err)
		fmt.Fprintln(os.Stderr, string(out))
		// Keep the stash rather than assume nothing changed: the .pkg has two
		// components (cli, app) each with their own postinstall, so a failure
		// partway through is a partial-replace, not necessarily a no-op. Safer
		// to leave the pre-upgrade copy available for manual recovery than to
		// guess it wasn't needed.
		fmt.Fprintln(os.Stderr, "the pre-upgrade version is stashed at", stashDir, "in case manual recovery is needed")
		return 1
	}
	_ = os.RemoveAll(stageDir)
	fmt.Println("applied — the new binary and app are on disk; what is running has not been touched yet")

	// Retired keys must never be silently dropped (the same rule that keeps
	// vpn.enabled/failClosed/allowlist parsed-but-reported applies here): the
	// NEW binary is on disk now, so ask IT — not this process's own, possibly
	// older, validate — what it thinks of the existing config, before this
	// process goes anywhere near restarting into it. Matched against
	// cmdValidate's actual wording ("no longer has any effect"), not the word
	// "retired" — that word never appears in what it prints.
	if out, err := exec.Command("/usr/local/bin/dezhban", "validate", "--config", defaultConfigPath()).CombinedOutput(); err == nil {
		if strings.Contains(string(out), "no longer has any effect") {
			fmt.Println("--- the new version reports config keys that no longer have an effect ---")
			fmt.Print(string(out))
			fmt.Println("---------------------------------------------------------------------------")
		}
	}

	if *noActivate {
		fmt.Println("--no-activate: not restarting. Activate later with: sudo dezhban restart")
		return 0
	}

	version := strings.TrimSuffix(strings.TrimPrefix(filepath.Base(pkgPath), "dezhban-"), ".pkg")
	return activate(stashDir, version)
}

// stagedPkg finds the single .pkg upgrade download left in dir.
func stagedPkg(dir string) (string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) == 0 {
		return "", fmt.Errorf("nothing staged — run 'sudo dezhban upgrade download' first")
	}
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".pkg") {
			return filepath.Join(dir, e.Name()), nil
		}
	}
	return "", fmt.Errorf("no .pkg found in %s", dir)
}

// execVersionTimeout bounds the `<bin> version` call below. Generous for what
// is a print-and-exit path, but it must exist: the binary being asked is a
// STASHED copy left behind by an upgrade that may itself have been
// interrupted, so "corrupt enough to hang" is squarely in range — and this
// runs on the recovery path, where blocking forever is the one outcome an
// operator already dealing with a wedged install cannot debug.
const execVersionTimeout = 5 * time.Second

// execVersion runs `<bin> version` and returns the bare version string —
// buildStamp.line()'s "dezhban " prefix stripped, so the result is directly
// comparable via update.ClassifyStash. Returns "" on any failure (bin
// missing, not executable, hung past execVersionTimeout, unexpected output):
// ClassifyStash already treats an empty/unparseable version as its safe
// StashUnknown verdict, so a failed exec here degrades to "refuse" rather
// than needing its own special case.
func execVersion(bin string) string {
	ctx, cancel := context.WithTimeout(context.Background(), execVersionTimeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, bin, "version").Output()
	if err != nil {
		return ""
	}
	return strings.TrimPrefix(strings.TrimSpace(string(out)), "dezhban ")
}

// runningVersion reports the version of the daemon process that is actually
// executing, read from the snapshot it publishes. Returns "" when that cannot
// be established — no state file, an unreadable one, or a daemon predating
// state.Snapshot.Version — which ClassifyStash maps to its safe StashUnknown
// verdict, so the caller refuses rather than guesses.
//
// Note there is deliberately no freshness check here. The question is "did
// version X ever run on this host", and a snapshot is proof that the process
// which wrote it was executing X at the time — that stays true no matter how
// old the snapshot is, or whether the daemon is still up now. A terminal
// "stopped" snapshot is equally good evidence: it means that version ran and
// then exited, which is still an activation that happened.
func runningVersion() string {
	snap, err := state.Read(defaultStatePath())
	if err != nil {
		return ""
	}
	return snap.Version
}

// slogCloser pairs a logger with the file handle backing it, so callers can
// flush/close explicitly instead of leaking the handle for the process's
// remaining lifetime (this runs inside a one-shot CLI command, not the
// long-lived daemon, which owns closing its own log handle differently).
type slogCloser struct {
	*slog.Logger
	fw *logging.FileWriter
}

func (s *slogCloser) Close() { _ = s.fw.Close() }

// upgradeLogger writes into the daemon's own persistent log file (rather than
// a separate one), so the activation window this opens is auditable in the
// same place every other enforcement event already is.
func upgradeLogger() (*slogCloser, error) {
	fw, err := logging.OpenFile(defaultLogPath())
	if err != nil {
		return nil, err
	}
	return &slogCloser{Logger: slog.New(logging.NewTextHandler("info", fw)), fw: fw}, nil
}

// activate performs the ONLY step that opens an enforcement gap: it re-checks
// the activation gate at this exact instant (not whatever it was at download
// time — a payload staged before FULL BLOCK engaged must not activate into
// it), discloses the window to the operator, restarts, and waits for a
// healthy snapshot. A restore-on-failure keeps the stash as the safety net;
// success clears it, since the stash only exists for this risk window.
func activate(stashDir, version string) int {
	gate := update.CanActivate(defaultStatePath())
	if !gate.OK {
		fmt.Println("applied, but NOT activated:", gate.Reason)
		fmt.Println("the previous version is still running normally. retry activation later with: sudo dezhban restart")
		fmt.Println("(the rollback stash is kept until activation actually succeeds)")
		return 0
	}

	log, err := upgradeLogger()
	if err != nil {
		// Non-fatal: durable audit logging is a nice-to-have, not a reason to
		// refuse an otherwise-safe activation. The stdout messages below still
		// disclose the window to whoever is running this.
		fmt.Fprintln(os.Stderr, "warning: could not open the log file for the activation audit trail:", err)
	}

	fmt.Println("activating: restarting dezhban into the new version.")
	fmt.Println("enforcement pauses for the duration of the restart — typically ~2s, up to 30s if teardown is slow.")
	if log != nil {
		log.Info("upgrade: activation window opening", "gateReason", gate.Reason, "posture", gate.Posture)
	}

	restartedAt := time.Now()
	if code := cmdRestart(nil); code != 0 {
		if log != nil {
			log.Warn("upgrade: restart into the new version failed; rolling back")
			log.Close()
		}
		fmt.Fprintln(os.Stderr, "upgrade apply: restart failed — rolling back to the previous version")
		return rollback(stashDir)
	}

	snap, healthy := waitForHealthySnapshot(defaultStatePath(), restartedAt, 30*time.Second)
	if log != nil {
		if healthy {
			log.Info("upgrade: activation window closed — new version healthy", "posture", snap.Posture)
		} else {
			log.Warn("upgrade: activation window closed — new version did not report healthy in time", "posture", snap.Posture, "enforcementErr", snap.EnforcementErr)
		}
		log.Close()
	}
	if !healthy {
		fmt.Fprintln(os.Stderr, "upgrade apply: the new version did not report healthy within 30s — rolling back")
		return rollback(stashDir)
	}

	if err := update.ClearStash(stashDir); err != nil {
		// Non-fatal: the upgrade succeeded, and the stash is now just
		// left-over disk. A future `upgrade apply` resolves it on its own —
		// the activation that just landed is exactly what makes it classify
		// StashObsolete — so this needs no manual step. Surfaced anyway
		// rather than silently ignored: failing to delete a path we own
		// usually means something else is wrong with the state directory.
		fmt.Fprintln(os.Stderr, "warning: upgrade succeeded but could not clear the rollback stash:", err)
	}
	fmt.Printf("upgrade complete — now running v%s (%s)\n", version, render.Text(snap).Headline)
	return 0
}

// rollback restores the stashed pre-upgrade binary/app and restarts back into
// it. Best-effort by design: if THIS also fails, the operator is already
// being told loudly, and `dezhban panic` remains the escape hatch regardless
// of which version is on disk.
func rollback(stashDir string) int {
	fmt.Println("restoring the previous version...")
	if err := update.RestoreFile(stashDir, "dezhban", "/usr/local/bin/dezhban"); err != nil {
		fmt.Fprintln(os.Stderr, "rollback: could not restore the binary:", err)
		fmt.Fprintln(os.Stderr, "the stash is kept at", stashDir, "— restore it by hand, or reinstall")
		return 1
	}
	appRestored := true
	if err := update.RestoreDir(stashDir, "Dezhban.app", "/Applications/Dezhban.app"); err != nil {
		fmt.Fprintln(os.Stderr, "rollback: could not restore the app:", err)
		appRestored = false
	}
	if code := cmdRestart(nil); code != 0 {
		fmt.Fprintln(os.Stderr, "rollback: the restored version also failed to restart cleanly — run 'dezhban panic' and investigate")
		fmt.Fprintln(os.Stderr, "the stash is kept at", stashDir, "in case manual recovery is still needed")
		return 1
	}

	// The stash's only job was rollback insurance for THIS restart, and it just
	// did its job — clear it, or the next `upgrade apply` refuses over a
	// rollback that actually succeeded. Clearing HERE is load-bearing and not
	// merely tidy: a successful rollback restarts back INTO the stashed
	// version, so the running version now equals the stashed one and
	// ClassifyStash reads StashPending — indistinguishable, from the outside,
	// from an upgrade still waiting to activate. The classification cannot
	// resolve this case on a later run; only this code path knows the stash
	// was consumed. Done only when the app half also restored: if it didn't,
	// the stash is still the one intact copy of the working app bundle, and
	// manual recovery may still need it.
	if appRestored {
		if err := update.ClearStash(stashDir); err != nil {
			fmt.Fprintln(os.Stderr, "warning: rollback succeeded but could not clear the stash:", err)
		}
	} else {
		fmt.Fprintln(os.Stderr, "the stash is kept at", stashDir, "— the app half of the restore failed; see above")
	}
	fmt.Println("rolled back — the previous version is running again")
	return 1 // the upgrade itself still failed; report non-zero even though rollback succeeded
}

// waitForHealthySnapshot polls the state file for a snapshot published AFTER
// `after` (so a stale pre-restart snapshot can never read as proof the NEW
// process is healthy) that is neither the terminal "stopped" posture nor
// carrying an EnforcementErr — the same "a set EnforcementErr means posture
// was not actually achieved" rule state.Snapshot's own doc comment states.
func waitForHealthySnapshot(path string, after time.Time, budget time.Duration) (state.Snapshot, bool) {
	deadline := time.Now().Add(budget)
	var last state.Snapshot
	for {
		if snap, err := state.Read(path); err == nil {
			last = snap
			if snap.Time.After(after) && snap.Posture != render.PostureStopped && snap.EnforcementErr == "" {
				return snap, true
			}
		}
		if time.Now().After(deadline) {
			return last, false
		}
		time.Sleep(500 * time.Millisecond)
	}
}
