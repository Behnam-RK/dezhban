# Agent plan: fork of dezhban to a VPN kill switch with "protected destinations"

Date: 2026-12-03
Base: github.com/Behnam-RK/dezhban (Hippocratic License 3.0 Core + Dezhban named-entity restriction since upstream commit de519b3, 2026-08-21; NOT MIT. Go 1.26+, Swift menubar app in gui/macos)
Fork from `main`, not from a tag (tags are behind main). Pin the fork-point commit hash in the first commit message.

## 0. For the human: how to use this file

1. Give the agent this whole file plus ONE phase at a time (kickoff prompt in Appendix A).
2. One branch and one PR per task. Read every diff yourself. Firewall code can lock a machine out.
3. MVP = Phases 0 to 3. Phases 4 to 7 are improvements. Do not start them before the MVP works on your own machine.
4. Decisions only you can make (agents must ask, not guess). Status as of 2026-12-03 is in section 0.1.
   - New project name (this file uses NEWNAME as a placeholder; until you pick one, keep the name `dezhban`).
   - Which OS you test on first (start with the one you use daily; you can verify lockouts yourself there).
   - Whether hosts that only have iptables-legacy (no nftables) must be supported.
   - Whether to keep the macOS menubar app (gui/macos) or drop it to save work.

## 0.1 Decisions taken (2026-12-03)

- License: fork upstream `main` and keep upstream's license unchanged (section 5.2 of it requires derivative works to stay under it). Only code up to upstream d0422b8 is MIT.
- Name: keep `dezhban` for now; the rename is deferred to its own mechanical commit.
- First test OS: Linux (nftables).
- macOS menubar app: keep it in the tree, but do not extend it for new features (skip the Swift steps of Appendix B).
- iptables-legacy: still open; ask before Phase 7.
- Fork point: upstream `main` at 602ae5d1f30ac34b83445df2f2500f3a662bb71a (v0.15.1).

## 0.2 Corrections found while reading the code (2026-12-03)

Section 2 was written from the README and package docs; the code differs:

- The redial window key is `vpn.redialWindow` (not `vpn.reconnectWindow`), plus a separate manual `vpn.switchWindow` and `vpn.pauseMax`. See the repo CLAUDE.md for the three sanctioned triggers.
- Doc paths: `docs/concepts/modes.md`, `docs/concepts/glossary.md`, `docs/contribute/architecture.md`, `docs/contribute/testing.md`. There is no `docs/safety.md` or `docs/acceptance.md`.
- ADR-0001 is "collapse two enforcement modes into one guard-only product". It deleted a destination-IP mode as "a strictly weaker product". Phase 2's PROTECT-ONLY mode (other traffic NOT guarded) reintroduces a selective mode, so its ADR must explicitly supersede or amend ADR-0001, not just cite it.
- `internal/vpnimport` already reads WireGuard `.conf`, OpenVPN `.ovpn`, and V2Ray/sing-box JSON (by extension, then content sniffing). Phase 3 adds share links, Xray `vnext`/`servers` shapes if missing, and Clash YAML. The stdlib has no YAML parser, so Clash YAML needs either a new dependency (ask) or a minimal hand-written reader.
- `internal/netdetect` classifies tunnels by name: prefixes `utun tun tap wg ipsec nordlynx proton gpd`, keywords `wireguard openvpn tap-windows tunnel vpn`, and requires a global-unicast address.

## 1. What we are building

1. A kill switch that runs beside any full-tunnel VPN client (WireGuard, OpenVPN, and sing-box/Xray based clients such as Hiddify or v2rayN in TUN mode) on Windows, macOS and Linux.
2. A **protected destinations** list: IPs and CIDRs (domains later) that may leave the machine ONLY through the VPN tunnel interface. If the VPN is down or leaking, those destinations are unreachable. Everything else keeps working.
3. **Import of server endpoints** from share links and configs (vless, vmess, trojan, ss, hysteria2, tuic links; WireGuard .conf; sing-box and Xray JSON; Clash YAML) so the user never hand-types a server address.

Non-goals: not a VPN client, no protocol implementation, no telemetry, no cloud service, no proxy-only mode (SOCKS/HTTP proxies without a TUN device cannot be guarded by an interface guard; document this).

## 2. Ground truth about the base repo

Taken from the README, package docs and PR #39. Anything marked (verify) must be confirmed in the code before relying on it.

- Enforcement model: an always-on **interface guard**. Only the VPN tunnel may carry traffic off the machine, so a drop is cut at once. Postures: STANDBY (no rules, before any tunnel was ever seen), GUARD, FULL BLOCK (exit in a blocked country), SWITCH WINDOW (bounded, self-closing relaxation so the VPN can redial; default 30s via `vpn.reconnectWindow`).
- Two modes: VPN guard (`vpn.enabled: true`, primary) and a country-blocklist fallback (`vpn.enabled: false`, destination-aware, reactive, default off).
- Three layers: `internal/monitor` (public IP and country, multi-provider) -> `internal/decision` (verdict) -> `internal/firewall` (Backend). `internal/runner` ties them into the daemon loop.
- Backend interface includes at least `Apply`, `IsBlocked`, `Unblock`, `Cleanup` (verify exact signatures). OS backends: `pf_darwin.go`, `nft_linux.go`, `wfp_windows.go` (verify names).
- Other packages: `command` (root command file), `control` (unix socket for block/unblock/switch), `learned` (persisted VPN endpoints), `netdetect` (finds tunnel interfaces), `vpnimport` (extracts endpoints from "common client config formats"; which formats exactly: verify), `state` (posture JSON, read by the menubar app and `status --json`), `render` (human text and menubar key), `svc` (service on launchd/systemd/Windows), `update` (self-upgrade), `atomicfile`, `privilege`, `logging`, `config`.
- Safety features that must never regress: `dezhban panic` (teardown, needs no daemon and takes no lock), a panic-disarm marker that stops automatic re-apply after panic, a single-instance lock on `run`, enforcement verification (re-applies rules if something removes them, `vpn.advanced.verifyInterval`, default 1m), installer registers the service but does NOT arm enforcement.
- IPv6 and DNS are already blocked at layer 3 in guard mode (PR #39 says so).
- Config is JSON with duration strings; resolved from `--config`, then `$DEZHBAN_CONFIG`, then the system path. Validation lives in `config.Validate()`. Endpoints are resolved via `config.EffectiveEndpoints`.
- Tests: schema, reload and round-trip tests are exhaustive over config keys (a new key you forget to wire makes them fail, which is useful). Ruleset rendering has byte-exact golden tests. `docs/contribute/testing.md` lists privileged on-host checks CI cannot run.
- Docs layout: `docs/usage/{config,cli,troubleshooting}.md`, `docs/concepts/glossary.md`, `docs/adr/` (ADR-0001 deliberately removed "a la carte" security options; ADR-0008 arm-at-boot; ADR-0010 tunnel liveness), `docs/{modes,architecture,safety,acceptance}.md`. The repo has its own `CLAUDE.md` with non-negotiables.
- Build: `task build` (go-task) or `go build ./cmd/dezhban`.

## 3. Rules for every agent session (non-negotiable)

1. First read: `CLAUDE.md`, `docs/architecture.md`, `docs/safety.md`, `docs/modes.md`, ADR-0001, ADR-0008, ADR-0010. Treat their rules as binding. If a task conflicts with them, STOP and ask the human.
2. **Never apply real firewall rules on the machine that runs your session.** Test Linux rules inside a throwaway network namespace or container (`docker run --cap-add=NET_ADMIN`, or `unshare -n`). Windows and macOS privileged checks are for the human to run on a test machine.
3. `panic`, `unblock` and service-lifecycle commands stay lock-free and keep working with no daemon. Do not add any dependency (network, DNS, file, lock) to them.
4. Default behavior must not change. With no new config, rulesets must be byte-identical to before. Do not edit existing golden files; add new ones.
5. Fail closed for protected traffic, fail open for the host: an error reading or applying the backend must never be treated as proof rules are gone (existing discipline), and a crash must not leave the machine blocked without `panic` working.
6. No new outbound network calls without asking. No telemetry. Never log credentials: share links contain UUIDs and passwords; keep only host and port.
7. No new dependencies without asking. Never copy code from GPL projects (sing-box, Hiddify, Xray) into this code base (its license is not GPL-compatible); read their formats from public docs only.
8. Do not refactor outside the task. Do not rename things not in scope. Small commits.
9. Every task ends green: `go build ./... && go vet ./... && go test -race ./...`, plus cross-builds `GOOS=windows GOARCH=amd64`, `GOOS=linux GOARCH=amd64`, `GOOS=darwin GOARCH=arm64`, plus `gofmt`.
10. Every new config key touches all of Appendix B. Update docs (`docs/usage/config.md`, glossary, troubleshooting) and CHANGELOG in the same PR.
11. If you could not run something (privileged check, other OS), say so explicitly in the PR description. Never claim it was verified.
12. Security-sensitive changes (firewall rules, lock, update, parsers of untrusted input) get a short "how this can lock the user out or leak" section in the PR.

## 4. Phases

### Phase 0: Fork hygiene (no behavior change)

Goal: an independent, renamed, license-compliant fork that builds and passes the same tests as upstream.

Tasks:
- Fork on GitHub, add the original as the `upstream` remote (to cherry-pick bug fixes later).
- Keep the LICENSE (Hippocratic 3.0 Core + Part A; Part B must stay byte-identical to the published text) and the original copyright line; add the new owner's line and a "modified version" notice (license section 5.1). Add a README "Fork of dezhban by Behnam RK" attribution.
- Ask the human for NEWNAME, then rename in ONE mechanical commit with no other changes: Go module path and imports, binary, service name and ids, state and config directories, install scripts and URLs, macOS bundle id, docs.
- **Disable upstream self-update.** Replace the repository constant and the release-verification public key in `internal/update` (and generate a new key with `tools/relsign`), otherwise `upgrade` could install upstream binaries over the fork. Until a key exists, make `upgrade` refuse with a clear message.
- Reset CHANGELOG to a fork start entry.

Acceptance: `go build ./... && go test ./...` give the same results as upstream at the pinned commit; `grep -ri "behnam"` matches only LICENSE and attribution; `upgrade check` never contacts the upstream repository.

### Phase 1: Baseline and client compatibility

Goal: know exactly which VPN clients the tunnel detection works with, before building on it.

Tasks:
- Run the full test suite in a clean Linux container and record the baseline.
- Read `internal/netdetect`. Write down how it recognises tunnel interfaces on each OS.
- Create `docs/usage/clients.md`: table of client x OS with tunnel interface name observed, auto-detected yes/no, notes. Rows: official WireGuard, OpenVPN, Hiddify, v2rayN, and any sing-box TUN setup.
- Add detection patterns and unit tests (with recorded interface-name fixtures) for names that are missed.
- The agent cannot observe real clients. Produce a short checklist for the human: for each client, connect in TUN mode, run `dezhban monitor` and `dezhban doctor`, paste the output.
- Document that proxy-only mode (no TUN device) is unsupported.

Acceptance: `clients.md` exists with honest "unverified" cells where nobody tested; new detection tests pass.

### Phase 2: Protected destinations (core feature)

Goal: IPs and CIDRs listed by the user can leave the host only through the tunnel interface.

Design (agent writes this as a new ADR first and waits for human approval before coding):
- This is a new explicit mode, not a silent option, because ADR-0001 removed a la carte security. Suggested: `vpn.protect` block with a mode that selects "selective" enforcement. Existing configs must stay valid and behave identically.
- New posture name shown everywhere (state, render, menubar), for example PROTECT-ONLY, with text that says plainly: other traffic is NOT guarded.
- Ruleset semantics: for each protected address or prefix, allow egress via the tunnel interface(s), drop egress via every other interface. All other traffic untouched. With no tunnel present, protected destinations are dropped. IPv4 and IPv6 supported.
- Validation: reject an entry that overlaps any VPN endpoint (it would block the tunnel handshake and lock the VPN out); reject 0.0.0.0/0 and ::/0 (use guard mode instead); reject domains (until Phase 6); normalise and de-duplicate; cap the list size.
- Reuse the runner's existing machinery: re-apply on tunnel up/down edges and endpoint refresh; extend `IsBlocked` verification per backend so removed protect rules are repaired; `panic`, `unblock` and standby remove them.
- Backends: extend `nft_linux.go` (a named set), `pf_darwin.go` (a table in the anchor), `wfp_windows.go` in the same style as the existing rules. Read how each backend builds rules before writing anything.
- CLI: `NEWNAME protect add|remove|list` over the control socket, same pattern as block/unblock.

Tests:
- Byte-exact render goldens per OS for the new ruleset; validation table tests (overlap with endpoint, default route, duplicates, IPv6).
- Runner tests with the fake Backend (see runner_test.go).
- Linux real-kernel test inside a disposable network namespace: protected IP unreachable via the non-tunnel interface, reachable via a dummy tunnel interface, unprotected traffic unaffected; after `panic` everything is open; after `nft flush ruleset` by hand, verification repairs within `verifyInterval`.

Acceptance: all of the above plus docs: a section "Selective mode is weaker than guard mode" in `docs/modes.md`.

### Phase 3: Share-link and config import

Goal: `NEWNAME vpn import <file|->` extracts server endpoints so the guard allows the VPN to connect.

Tasks:
- Read `internal/vpnimport` and list which formats it already supports.
- Add parsers (extract ONLY host and port, never keep keys, UUIDs or passwords): `vless://`, `vmess://` (base64 JSON), `trojan://`, `ss://` (legacy and SIP002), `hysteria2://` and `hy2://`, `tuic://`, WireGuard `[Peer] Endpoint`, sing-box JSON (`outbounds[].server/server_port` and wireguard endpoints), Xray JSON (`outbounds[].settings.vnext[]` and `servers[]`), Clash YAML (`proxies[]`).
- Input is a file or stdin (a pasted list of links is fine). **Do not fetch subscription URLs** in this phase: the fetch would run while the guard may be armed, or leak outside the tunnel. Tell the user to paste the content instead.
- The command shows the extracted endpoints and writes nothing until confirmed (dry run by default).
- A server given as a domain: check how `EffectiveEndpoints` resolves it and whether that works while the guard is armed; document or fix within the existing pattern.
- Treat input as untrusted: size limits, no panics, Go native fuzz tests (`go test -fuzz`) for every parser, secrets never in logs or errors.

Acceptance: table-driven tests with fake but realistic samples for every format; fuzz targets exist and run clean for a short budget; a test asserts credentials never appear in any output.

### Phase 4: Events journal and user-session notifier (improvement)

Goal: the user finds out when the VPN dropped or leaked. This was the original pain.

Tasks:
- `internal/events`: append-only JSON lines in the state directory with a size cap and rotation, written through the existing atomic or locked patterns. Events: tunnel down and up, cut, restored, rule repair, panic, window open and close, protect applied. Root-owned file.
- `NEWNAME events [--follow] [--json]`.
- A separate user-session helper `NEWNAME notify` that tails `state.json` (the daemon runs as root and must not spawn UI): macOS `osascript`, Linux `notify-send` when present, Windows the simplest dependency-free approach, otherwise document Windows as unsupported. Escape all strings passed to external commands.
- Do NOT add a hook that runs arbitrary commands as root.

Acceptance: simulated drop produces the right events and exactly one notification; helper works without root.

### Phase 5: Leak self-test (improvement)

Goal: let the user prove blocking works.

Tasks:
- `NEWNAME leaktest`, opt-in, prints a clear warning first: it attempts one connection to a public address OUT OF the non-tunnel interface and treats success as a LEAK (exit code 2).
- Bind to the physical interface per OS (Linux SO_BINDTODEVICE, macOS IP_BOUND_IF, Windows IP_UNICAST_IF; verify, fall back to source-address binding and document the limitation).
- Only runs when armed; refuses in STANDBY.

Acceptance: passes inside the Linux namespace test (blocked) and fails when rules are removed.

### Phase 6: Domains in the protect list (experimental)

Goal: `example.com` entries protected as their resolved IPs.

Rules:
- Wildcards (`*.example.com`) are not supported and the docs must say why (DNS cannot enumerate subdomains).
- Resolve through the tunnel (or only while the tunnel is up), refresh on an interval, keep the last known set on failure (never fail open because DNS failed), union with a grace period for rotated addresses, cap the total.
- CDN-shared IPs will block unrelated sites; document it.
- Behind its own config key, marked experimental.

Acceptance: tests with a fake resolver covering failure, rotation and cap; rule updates are applied atomically through the Backend.

### Phase 7: Packaging, privacy and distro coverage

Tasks:
- Release pipeline with your own signing key, install scripts pointing at your repo, .deb/.rpm/tarball, macOS pkg, Windows installer.
- Make geo/exit-country checks optional and document every host the daemon contacts (the monitor queries public IP and country providers). A privacy tool must not phone home by default.
- Linux distro matrix in CI using containers (Debian, Ubuntu, Fedora, Alpine, Arch): build, unit tests, rendered-ruleset tests, and a privileged namespace smoke test where the runner allows it. Windows and macOS use hosted runners with admin rights.
- Document the support matrix honestly (what is tested in CI, what only on a human's machine).
- If the human wants iptables-legacy hosts: add a backend behind the same interface in its own phase.

## Appendix A: kickoff prompt (paste per phase)

> You are working in the repository NEWNAME (a fork of dezhban). Read AGENT_PLAN.md fully, then the files listed in section 3 rule 1. Implement ONLY Phase N. Work on a new branch. Follow every rule in section 3. Before writing code, summarise your understanding of the relevant packages and list the files you will touch; for Phase 2 write the ADR and stop for approval. When finished, report: what changed, tests added, commands run with results, what you could NOT verify, and any conflict with the repo's CLAUDE.md or ADRs.

## Appendix B: checklist when adding a config key (verify against the repo)

- `internal/config/config.go` (parse and serialise), `schema.go` (exposed tunables), `reload.go` (live-reload or restart-required), `Validate()`
- `internal/runner/reload.go` if the setting is live
- `cmd/dezhban/config_cmd.go` and the round-trip and reload tests in `cmd/dezhban` and `internal/config`
- `internal/state` and `internal/render` if the setting changes what is shown
- `gui/macos/Sources/DezhbanCore/SettingsFields.swift` (hand-maintained key list) and `Snapshot.swift` if state fields change, plus their Swift tests
- `docs/usage/config.md`, `docs/concepts/glossary.md`, `docs/usage/troubleshooting.md`, `CHANGELOG.md`, sample files in `configs/`

## Appendix C: sources

- dezhban README and package docs: https://pkg.go.dev/github.com/behnam-rk/dezhban@v0.6.0
- PR #39 (verification, lock, panic-disarm, architecture hints): https://github.com/Behnam-RK/dezhban/pull/39
- License: Hippocratic License 3.0 (Core) with the Dezhban named-entity restriction, (c) 2026 Behnam RK (MIT only up to upstream d0422b8)
