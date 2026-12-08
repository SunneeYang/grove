---
status: accepted
---

# Fork-Aligned Default Keymap and Diff-Only Customizable GUI Shortcuts

Grove GUI adopts Fork 2.72's macOS keyboard shortcuts as its single default keymap—adding lightweight Fork parity actions (`Show HEAD`, `⌘1`/`⌘2` second-press focus/jump, `Stage / Unstage Selected File`, `Commit & Push`, `Discard Selected File`) while leaving multi-pane sidebar toggles unbound by default—and stores user customizations under `[shortcuts]` in `config.toml` as diff-only overrides using portable `CmdOrCtrl+...` accelerators (`""` for explicit unbinds), with inline conflict refusal via MyGo's native `ShortcutRecorder`.

## Considered Options

- **Dual keymap presets (`Fork` vs `Grove Classic`)**: Rejected to avoid maintaining parallel defaults, preset migration, and extra settings UI when users can rebind any command individually.
- **Persisting the full keybinding table**: Rejected because saving unchanged defaults freezes users onto stale bindings whenever Grove adds or refines default shortcuts; diff-only storage lets omitted keys inherit new defaults while `""` unambiguously represents an intentional unbind.
- **Steal-on-conflict rebinding**: Rejected because silently unbinding an existing command causes surprise breakage and fights MyGo's `ShortcutRecorder`, which refuses accelerators already registered in the native menu bar.

## Consequences

- Command IDs in `[shortcuts]` become part of the persisted user config contract and must remain stable across releases.
- Startup loading must tolerate invalid accelerators, unknown command IDs, or hand-edited duplicates by falling back to defaults and surfacing a non-blocking Toast instead of failing GUI startup.
- Moving `Create Tag…` to Fork 2.72's `⇧⌘G` shifts Grove's default `Global Hotkey` (`Show / Hide Grove`) to `⌥⌘G`; recording any shortcut temporarily pauses `GlobalShortcut` registration so the current global hotkey can be re-recorded cleanly.
- TUI (`cmd/grove`) keybindings remain completely separate and unaffected.
