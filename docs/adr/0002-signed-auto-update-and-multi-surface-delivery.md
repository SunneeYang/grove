---
status: accepted
---

# Signed Multi-Surface Auto-Update via Static GitHub Release Manifests

Grove delivers stable updates exclusively from GitHub Releases (`SunneeYang/grove`) through per-platform static manifests (`releases/latest/download/update-<target>.json`) paired with detached Ed25519 manifest signatures (`update-<target>.json.sig`) rather than the GitHub REST API, using `mygo.Updater` (fronted by a manifest-verifying `UpdateSource`) with full `mygo delta 1` (file-level SHA-256 deduplication + DEFLATE-bsdiff across the last 3 releases) on macOS and Windows desktop GUIs, an in-app signed APK download plus a minimal Kotlin `FileProvider`/`ACTION_VIEW` installer module backed by a persistent Android Release Keystore on Android, non-blocking notify-only checks in interactive TUI (including signed `update-linux-{amd64,arm64}.json` feeds, never in scripted CLI subcommands), existing client-version-aligned `PlanOfferUpgrade` prompts for Linux SSH `remote-serve`, and Marketplace/Open VSX updates for the VS Code extension.

## Considered Options

- **GitHub Releases REST API (`/repos/.../releases/latest`) + `SHA256SUMS.txt`**: Rejected because unauthenticated API calls are capped at 60 requests/hour per IP (breaking shared office/NAT networks) and unsigned checksum files provide weaker integrity guarantees than pinned Ed25519 signatures bound to app ID, target, version, and digest.
- **Full `.tar.gz` or file-dedup-only desktop updates (skipping bsdiff)**: Rejected because bundled `dugite-native` Git makes up ~80% of desktop archives (~44–67 MB compressed), and `mygo`'s MIT-licensed DEFLATE-bsdiff adds negligible client overhead (32 KiB streaming patch buffer) while shrinking routine desktop updates from ~75 MB to ~2–5 MB with automatic fallback to full archives.
- **Android browser-redirect download or debug-signed APK releases**: Rejected because browser handoff cannot support background `Auto` downloads or in-app signature verification, and ephemeral debug keystores prevent Android from performing in-place APK upgrades.
- **Native Sparkle / WinSparkle frameworks**: Rejected because they require CGO and Apple Developer ID/notarization workflows, whereas `mygo.Updater` keeps `CGO_ENABLED=0`, handles macOS exit-time atomic bundle swaps without triggering Gatekeeper quarantine on subsequent updates, and provides automatic crash rollback.
- **Updating Linux `remote-serve` directly to GitHub latest regardless of local client version**: Rejected because upgrading a remote agent ahead of the local client risks RPC protocol skew; aligning remote upgrades to the local client version via a single build-injected version source (`internal/buildinfo`) guarantees compatibility.

## Consequences

- Ed25519 public keys are embedded at build time via `-ldflags`, while the Ed25519 private key and Android Release Keystore must remain strictly out of Git (injected via environment variables or CI secrets) and preserved across releases—losing either breaks seamless upgrades for installed users.
- All surfaces must read their version from one build-injected source (`internal/buildinfo`), replacing hardcoded `"0.7.0"` literals across `cmd/grove`, `internal/remote/server`, `Makefile`, and packaging scripts.
- Root `CHANGELOG.md` (`## <version>` sections) becomes the single source of truth for release notes embedded into `update-<target>.json`.
- Desktop GUI and TUI share `[update]` (`policy = "notify" | "auto" | "manual"`, `skipped_version`) in `~/.config/grove/config.toml`; Android stores its update preferences in app-private storage.
- `Auto` mode pauses background downloads whenever `mygo.Network.Status().Metered` is true (degrading to a manual confirmation prompt), and read-only/unwritable desktop install locations (such as running from a mounted `.dmg`) retain update notifications while falling back to opening the GitHub Release download page.
- `Restart to Update` guards active Git write/network operations and connected Peer sessions with a confirmation prompt, and startup surfaces `mygo.Updater.RolledBack()` once via a persistent warning toast.
