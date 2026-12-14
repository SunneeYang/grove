# Grove

Multi-repository Git control plane with a desktop GUI and terminal interface.

## Keyboard & Commands

**Command**:
A named, invocable user action in Grove GUI exposed through menus, toolbars, or keyboard dispatch.
_Avoid_: Action item, menu entry, handler

**Shortcut**:
A customizable key combination bound to a Command that triggers while Grove is the active application, or cleared to remain unbound.
_Avoid_: Hotkey, accelerator, keymap entry, 快进键

**Global Hotkey**:
A system-wide customizable key combination that shows or hides Grove even when another application has focus.
_Avoid_: Global shortcut, app shortcut

**Shortcut Override**:
A user-defined deviation from a Command's default Shortcut or the Global Hotkey—either a replacement key combination or an explicit unbind—stored so unchanged defaults keep following product updates.
_Avoid_: Custom keymap, full binding table

**Direct Action**:
A fixed contextual key (`Esc`, `⌫`/`Del`) or pointer gesture (`Double-click`, `⇧+Click`, `Drag`) tied to the focused view or selection rather than a customizable Command.
_Avoid_: Fixed shortcut, built-in hotkey

## Updates

**Update Policy**:
The user-chosen update behavior for a Grove client: `Notify` (check automatically and prompt before downloading), `Auto` (check and download in the background, waiting for install or restart), or `Manual` (check only when invoked).
_Avoid_: Update mode, auto-update toggle, update setting

**Release Manifest**:
The signed per-platform publication record declaring the latest release version, release notes, full install package, and optional incremental deltas.
_Avoid_: Update JSON, feed file, version response

**Staged Update**:
A downloaded and verified update waiting locally to replace the running app on restart or exit without interrupting active work.
_Avoid_: Pending download, cached installer

**Skipped Version**:
A release version explicitly dismissed by the user so background reminders stay silent until a newer release is published, while manual checks can still install it.
_Avoid_: Ignored version, muted release

**Remote Agent Upgrade**:
The consent-gated prompt shown when connecting to a Linux SSH host whose remote agent is older than the local Grove client version.
_Avoid_: Agent auto-update, remote sync
