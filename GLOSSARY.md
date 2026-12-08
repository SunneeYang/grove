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
