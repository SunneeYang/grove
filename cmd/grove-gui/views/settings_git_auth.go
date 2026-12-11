package views

import (
	"cmp"
	"slices"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"grove/cmd/grove-gui/theme"
	"grove/internal/config"
	"grove/internal/core/auth"
)

var settingsGitAuthSearch = [][]string{
	{"GIT TOOLCHAIN", "Git Source Auto Bundled System Custom", "Custom Git Path binary version LFS"},
	{"GLOBAL GIT IDENTITY", "Name user.name", "Email user.email"},
	{"HTTPS CREDENTIALS (OS KEYCHAIN)", "credential.helper OS Keychain Host URL Username Token Password PAT"},
	{"SSH KEYS", "SSH Keys ~/.ssh Copy Public Key Default Ed25519 Generate Passphrase Test Connection"},
}

func gitAuthMatches(query string, group int, terms ...string) bool {
	all := append([]string{"Git & Auth", settingsGitAuthSearch[group][0]}, terms...)
	return settingMatches(query, all...)
}

func settingsGitAuthSearchCount(query string) int {
	count := 0
	for i, group := range settingsGitAuthSearch {
		for _, item := range group[1:] {
			if gitAuthMatches(query, i, item) {
				count++
			}
		}
	}
	return count
}

func settingsGitAuth(read func() *ViewModel, palette settingsPalette, act Actions, query string) {
	initialCfg := settingsConfig(read)
	initialAuth := ui.Untrack(read).AuthSettings

	gitSource := ui.NewSignal(cmp.Or(initialCfg.Git.Source, config.GitSourceAuto))
	gitPath := ui.NewSignal(initialCfg.Git.GitPath)
	gitErr := ui.NewSignal("")
	savingGit := false

	lastGitCfg := initialCfg.Git
	ui.Watch(func() config.GitConfig { return settingsConfig(read).Git }, func(next, _ config.GitConfig) {
		if gitSource.Peek() == cmp.Or(lastGitCfg.Source, config.GitSourceAuto) {
			gitSource.Set(cmp.Or(next.Source, config.GitSourceAuto))
		}
		if gitPath.Peek() == lastGitCfg.GitPath {
			gitPath.Set(next.GitPath)
		}
		lastGitCfg = next
	})
	lastSaved := ui.Untrack(read).SettingsSaved
	ui.Watch(func() uint64 { return read().SettingsSaved }, func(saved, _ uint64) {
		if saved != lastSaved {
			lastSaved = saved
			if savingGit {
				savingGit = false
				gitErr.Set("")
			}
		}
	})
	ui.Watch(func() string { return read().SettingsError }, func(msg, _ string) {
		if msg != "" && savingGit {
			savingGit = false
			gitErr.Set(msg)
		}
	})

	idName := ui.NewSignal(initialAuth.GlobalIdentity.Name)
	idEmail := ui.NewSignal(initialAuth.GlobalIdentity.Email)
	keyName := ui.NewSignal("id_ed25519")
	keyComment := ui.NewSignal(initialAuth.GlobalIdentity.Email)
	keyPassphrase := ui.NewSignal("")
	lastLoadedID := initialAuth.GlobalIdentity
	ui.Watch(func() auth.GitIdentity { return read().AuthSettings.GlobalIdentity }, func(next, _ auth.GitIdentity) {
		if idName.Peek() == lastLoadedID.Name {
			idName.Set(next.Name)
		}
		if idEmail.Peek() == lastLoadedID.Email {
			idEmail.Set(next.Email)
		}
		if keyComment.Peek() == lastLoadedID.Email {
			keyComment.Set(next.Email)
		}
		lastLoadedID = next
	})

	credHost := ui.NewSignal("")
	credUser := ui.NewSignal("")
	credSecret := ui.NewSignal("")
	sshHost := ui.NewSignal("github.com")
	// Clear secret input signals immediately if the tab/dialog unmounts.
	ui.OnCleanup(func() {
		credSecret.Set("")
		keyPassphrase.Set("")
	})

	busy := func() bool {
		vm := read()
		return vm.SettingsSaving || vm.AuthSettings.Busy
	}

	saveGitConfig := func(mutate func(*config.GitConfig)) {
		if act.SaveConfig == nil || busy() {
			return
		}
		next := settingsConfig(read).Clone()
		mutate(&next.Git)
		gitErr.Set("")
		savingGit = true
		if err := act.SaveConfig(next, SettingsGitAuth, false); err != nil {
			savingGit = false
			gitErr.Set(err.Error())
		}
	}

	// 1. Git Toolchain
	if gitAuthMatches(query, 0, settingsGitAuthSearch[0][1], settingsGitAuthSearch[0][2]) {
		sources := [...]string{config.GitSourceAuto, config.GitSourceBundled, config.GitSourceSystem, config.GitSourceCustom}
		settingsGroup(palette, "GIT TOOLCHAIN", "", func() {
			settingsRow(palette, "Git Source", func() string {
				return "Choose bundled, system, or custom Git binary (rebuilds active Git services)."
			}, func() {
				segmentedControl(palette, []string{"Auto", "Bundled", "System", "Custom"}, func() int {
					idx := slices.Index(sources[:], gitSource.Get())
					if idx < 0 {
						return 0
					}
					return idx
				}, false, func(i int) {
					gitSource.Set(sources[i])
					gitErr.Set("")
				})
			})
		}, func() {
			ui.Column().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
				settingsLabel(palette, "Custom Git Path", func() string {
					return "Executable path used when Git Source is set to Custom."
				})
				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8), s.Wrap(true)).Children(func() {
					ui.TextInput(gitPath).Placeholder("/usr/local/bin/git").Label("Custom Git Path").Disabled(busy).
						Style(settingsInputStyle(palette, true), s.Grow(1), s.Basis(240), s.MinWidth(180))
					actionButton(palette, "Save Toolchain", func() ButtonVariant { return BtnPrimary },
						func() bool { return busy() || act.SaveConfig == nil }, func() {
							saveGitConfig(func(g *config.GitConfig) {
								g.Source = gitSource.Peek()
								g.GitPath = strings.TrimSpace(gitPath.Peek())
							})
						}).Style(s.Height(32), s.Padding(0, 12))
				})
				ui.Show(func() bool { return gitErr.Get() != "" }, func() {
					settingsErrorStrip(palette, gitErr.Get)
				})
			})
		}, func() {
			ui.Column().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8)).Children(func() {
					ui.Text("Active Toolchain").Style(s.Grow(1), s.FontWeight(s.Medium), palette.style(func(p theme.Palette) s.Attr {
						return s.Of(s.FontSize(p.FontBody), s.TextColor(p.TextPrimary))
					}))
					actionButton(palette, "Refresh", func() ButtonVariant { return BtnSecondary },
						func() bool { return read().AuthSettings.Loading || act.RefreshAuthSettings == nil },
						func() { safeCall(act.RefreshAuthSettings) }).Style(s.Height(28))
				})
				ui.Dynamic(func() {
					p := palette()
					st := read().AuthSettings
					tc := st.Toolchain
					if st.Loading && !st.Loaded {
						ui.Row().Style(s.Align(s.Center), s.Gap(8)).Children(func() {
							ui.Spinner().Style(s.Width(14), s.Height(14))
							settingsCaption(palette, "Inspecting Git toolchain…")
						})
						return
					}
					ui.Column().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
						ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6), s.Wrap(true)).Children(func() {
							if tc.Err != nil {
								Badge(p, "Git Error", p.Danger, p.DangerBg)
							} else {
								Badge(p, "Git · "+cmp.Or(tc.Source, "system"), p.HealthOK, p.HealthOK.Alpha(.12))
							}
							if tc.GitVersion != "" {
								Badge(p, tc.GitVersion, p.TextSecondary, p.BgControl)
							}
							if tc.GitPath != "" {
								settingsCaption(palette, tc.GitPath).Style(s.Font(theme.FontMono), s.SingleLine(true), s.Ellipsis("…"))
							}
						})
						ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6), s.Wrap(true)).Children(func() {
							if tc.LFSPath != "" {
								Badge(p, "Git LFS", p.HealthOK, p.HealthOK.Alpha(.12))
								if tc.LFSVersion != "" {
									Badge(p, tc.LFSVersion, p.TextSecondary, p.BgControl)
								}
								settingsCaption(palette, tc.LFSPath).Style(s.Font(theme.FontMono), s.SingleLine(true), s.Ellipsis("…"))
							} else {
								Badge(p, "Git LFS Not Found", p.TextMuted, p.BgControl)
							}
						})
						ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6), s.Wrap(true)).Children(func() {
							if tc.BundledAvailable {
								Badge(p, "Bundled Git Detected", p.Accent, p.AccentSubtle)
								settingsCaption(palette, tc.BundledPath).Style(s.Font(theme.FontMono), s.SingleLine(true), s.Ellipsis("…"))
							} else {
								Badge(p, "Bundled Git Not Installed", p.TextMuted, p.BgControl)
							}
						})
						if tc.Err != nil {
							settingsCaption(palette, tc.Err.Error()).Style(s.TextColor(p.Danger))
						}
					})
				})
			})
		})
	}

	// 2. Global Git Identity
	if gitAuthMatches(query, 1, settingsGitAuthSearch[1][1], settingsGitAuthSearch[1][2]) {
		settingsGroup(palette, "GLOBAL GIT IDENTITY", "", func() {
			ui.Column().Style(s.Width(s.Fill), s.Gap(10)).Children(func() {
				settingsCaption(palette, "Writes user.name and user.email to your global Git configuration.")
				ui.Row().Style(s.Width(s.Fill), s.Gap(10), s.Wrap(true)).Children(func() {
					ui.Column().Style(s.Grow(1), s.Basis(200), s.MinWidth(160), s.Gap(4)).Children(func() {
						settingsCaption(palette, "Name")
						ui.TextInput(idName).Placeholder("Your Name").Label("Global Git Name").Disabled(busy).
							Style(settingsInputStyle(palette, false), s.Width(s.Fill))
					})
					ui.Column().Style(s.Grow(1), s.Basis(220), s.MinWidth(160), s.Gap(4)).Children(func() {
						settingsCaption(palette, "Email")
						ui.TextInput(idEmail).Placeholder("you@example.com").Label("Global Git Email").Disabled(busy).
							Style(settingsInputStyle(palette, false), s.Width(s.Fill))
					})
				})
				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(10), s.Wrap(true)).Children(func() {
					actionButton(palette, "Save Identity", func() ButtonVariant { return BtnPrimary },
						func() bool { return busy() || act.SetGlobalIdentity == nil }, func() {
							act.SetGlobalIdentity(idName.Peek(), idEmail.Peek())
						}).Style(s.Height(32), s.Padding(0, 12))
					ui.Dynamic(func() {
						st := read().AuthSettings
						if st.IdentityStatus == "" {
							return
						}
						col := palette().Danger
						if st.IdentityOK {
							col = palette().HealthOK
						}
						settingsCaption(palette, st.IdentityStatus).Style(s.TextColor(col))
					})
				})
			})
		})
	}

	// 3. HTTPS Credentials (OS Keychain)
	if gitAuthMatches(query, 2, settingsGitAuthSearch[2][1]) {
		settingsGroup(palette, "HTTPS CREDENTIALS (OS KEYCHAIN)", "", func() {
			settingsRow(palette, "Credential Helper", func() string {
				return "Git stores HTTPS tokens in your OS keychain — Grove never saves secrets to config.toml."
			}, func() {
				ui.Dynamic(func() {
					p := palette()
					helper := read().AuthSettings.CredHelper
					if helper.Helper != "" {
						Badge(p, helper.Helper, p.HealthOK, p.HealthOK.Alpha(.12))
						return
					}
					Badge(p, "Not Configured", p.HealthWarn, p.HealthWarn.Alpha(.12))
					actionButton(palette, "Enable OS Keychain", func() ButtonVariant { return BtnSecondary },
						func() bool { return busy() || act.EnsureCredHelper == nil }, func() {
							act.EnsureCredHelper()
						}).Style(s.Height(30))
				})
			})
		}, func() {
			ui.Column().Style(s.Width(s.Fill), s.Gap(10)).Children(func() {
				ui.Row().Style(s.Width(s.Fill), s.Gap(10), s.Wrap(true)).Children(func() {
					ui.Column().Style(s.Grow(1), s.Basis(200), s.MinWidth(160), s.Gap(4)).Children(func() {
						settingsCaption(palette, "Host / URL")
						ui.TextInput(credHost).Placeholder("github.com").Label("Host / URL").Disabled(busy).
							Style(settingsInputStyle(palette, true), s.Width(s.Fill))
					})
					ui.Column().Style(s.Grow(1), s.Basis(160), s.MinWidth(140), s.Gap(4)).Children(func() {
						settingsCaption(palette, "Username")
						ui.TextInput(credUser).Placeholder("Username").Label("HTTPS Username").Disabled(busy).
							Style(settingsInputStyle(palette, false), s.Width(s.Fill))
					})
				})
				ui.Column().Style(s.Width(s.Fill), s.Gap(4)).Children(func() {
					settingsCaption(palette, "Token / Password")
					ui.TextInput(credSecret).Placeholder("Personal access token or password").Password(true).
						Label("Token / Password").Disabled(busy).
						Style(settingsInputStyle(palette, true), s.Width(s.Fill))
				})
				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8), s.Wrap(true)).Children(func() {
					actionButton(palette, "Check", func() ButtonVariant { return BtnSecondary },
						func() bool { return busy() || strings.TrimSpace(credHost.Get()) == "" || act.CheckHTTPSCred == nil }, func() {
							act.CheckHTTPSCred(strings.TrimSpace(credHost.Peek()))
						}).Style(s.Height(30))
					actionButton(palette, "Save to Keychain", func() ButtonVariant { return BtnPrimary },
						func() bool {
							return busy() || strings.TrimSpace(credHost.Get()) == "" ||
								strings.TrimSpace(credUser.Get()) == "" || credSecret.Get() == "" || act.SaveHTTPSCred == nil
						}, func() {
							secret := credSecret.Peek()
							credSecret.Set("")
							act.SaveHTTPSCred(strings.TrimSpace(credHost.Peek()), strings.TrimSpace(credUser.Peek()), secret)
						}).Style(s.Height(30), s.Padding(0, 12))
					actionButton(palette, "Remove", func() ButtonVariant { return BtnDanger },
						func() bool { return busy() || strings.TrimSpace(credHost.Get()) == "" || act.DeleteHTTPSCred == nil }, func() {
							credSecret.Set("")
							act.DeleteHTTPSCred(strings.TrimSpace(credHost.Peek()), strings.TrimSpace(credUser.Peek()))
						}).Style(s.Height(30))
				})
				ui.Dynamic(func() {
					st := read().AuthSettings
					if st.CredStatus == "" {
						return
					}
					p := palette()
					col := p.Danger
					if st.CredStatusOK {
						col = p.HealthOK
					}
					settingsCaption(palette, st.CredStatus).Style(s.TextColor(col))
				})
			})
		})
	}

	// 4. SSH Keys
	if gitAuthMatches(query, 3, settingsGitAuthSearch[3][1]) {
		ctx := ui.Current()
		settingsGroup(palette, "SSH KEYS", "", func() {
			settingsRow(palette, "Default SSH Key", func() string {
				if keyPath := settingsConfig(read).Git.SSHKeyPath; keyPath != "" {
					return "Using " + keyPath + " via GIT_SSH_COMMAND."
				}
				return "Using system default (~/.ssh/config and ssh-agent)."
			}, func() {
				actionButton(palette, "Use System Default", func() ButtonVariant { return BtnSecondary },
					func() bool { return busy() || settingsConfig(read).Git.SSHKeyPath == "" || act.SaveConfig == nil }, func() {
						saveGitConfig(func(g *config.GitConfig) { g.SSHKeyPath = "" })
					}).Style(s.Height(30))
			})
		}, func() {
			ui.Column().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
				ui.Text("Keys in ~/.ssh").Style(s.FontWeight(s.Medium), palette.style(func(p theme.Palette) s.Attr {
					return s.Of(s.FontSize(p.FontBody), s.TextColor(p.TextPrimary))
				}))
				ui.Dynamic(func() {
					p := palette()
					keys := read().AuthSettings.SSHKeys
					activeKey := settingsConfig(read).Git.SSHKeyPath
					if len(keys) == 0 {
						settingsCaption(palette, "No SSH public keys (*.pub) found in ~/.ssh.")
						return
					}
					ui.Column().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
						for _, key := range keys {
							k := key
							isActive := activeKey != "" && activeKey == k.PrivateKeyPath
							ui.Row().Style(s.Width(s.Fill), s.Padding(8, 10), s.Gap(8), s.Align(s.Center), s.Wrap(true),
								s.Radius(theme.RadiusMd), s.BorderWidth(1), s.BorderColor(p.BorderHairline),
								s.Background(p.BgCanvas)).Children(func() {
								ui.Column().Style(s.Grow(1), s.Basis(180), s.MinWidth(140), s.Gap(2)).Children(func() {
									ui.Row().Style(s.Align(s.Center), s.Gap(6), s.Wrap(true)).Children(func() {
										ui.Text(k.Name).Style(s.Font(theme.FontMono), s.FontSize(p.FontBodySm), s.FontWeight(s.Semibold), s.TextColor(p.TextPrimary))
										if k.KeyType != "" {
											Badge(p, k.KeyType, p.TextSecondary, p.BgControl)
										}
										if isActive {
											Badge(p, "Default", p.HealthOK, p.HealthOK.Alpha(.12))
										}
									})
									if k.Comment != "" {
										settingsCaption(palette, k.Comment).Style(s.SingleLine(true), s.Ellipsis("…"))
									}
								})
								actionButton(palette, "Copy Public Key", func() ButtonVariant { return BtnSecondary },
									func() bool { return k.PublicKey == "" }, func() {
										ctx.WriteClipboard(k.PublicKey)
										if act.ShowCopied != nil {
											act.ShowCopied("SSH public key")
										}
									}).Label("Copy Public Key " + k.Name).Style(s.Height(28))
								actionButton(palette, "Use as Default", func() ButtonVariant { return BtnSecondary },
									func() bool { return busy() || k.PrivateKeyPath == "" || isActive || act.SaveConfig == nil }, func() {
										saveGitConfig(func(g *config.GitConfig) { g.SSHKeyPath = k.PrivateKeyPath })
									}).Label("Use as Default " + k.Name).Style(s.Height(28))
							})
						}
					})
				})
			})
		}, func() {
			ui.Column().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
				settingsLabel(palette, "Generate Ed25519 Key", func() string {
					return "Creates a new Ed25519 key pair in ~/.ssh using ssh-keygen."
				})
				ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Wrap(true)).Children(func() {
					ui.Column().Style(s.Grow(1), s.Basis(140), s.MinWidth(120), s.Gap(4)).Children(func() {
						settingsCaption(palette, "Key Name")
						ui.TextInput(keyName).Placeholder("id_ed25519").Label("SSH Key Name").Disabled(busy).
							Style(settingsInputStyle(palette, true), s.Width(s.Fill))
					})
					ui.Column().Style(s.Grow(1), s.Basis(180), s.MinWidth(140), s.Gap(4)).Children(func() {
						settingsCaption(palette, "Comment")
						ui.TextInput(keyComment).Placeholder("you@example.com").Label("SSH Key Comment").Disabled(busy).
							Style(settingsInputStyle(palette, false), s.Width(s.Fill))
					})
					ui.Column().Style(s.Grow(1), s.Basis(160), s.MinWidth(140), s.Gap(4)).Children(func() {
						settingsCaption(palette, "Passphrase (optional)")
						ui.TextInput(keyPassphrase).Placeholder("Optional passphrase").Password(true).
							Label("SSH Key Passphrase").Disabled(busy).
							Style(settingsInputStyle(palette, true), s.Width(s.Fill))
					})
				})
				ui.Row().Style(s.Align(s.Center), s.Gap(8)).Children(func() {
					actionButton(palette, "Generate Ed25519 Key", func() ButtonVariant { return BtnSecondary },
						func() bool { return busy() || act.GenerateSSHKey == nil }, func() {
							pass := keyPassphrase.Peek()
							keyPassphrase.Set("")
							act.GenerateSSHKey(strings.TrimSpace(keyName.Peek()), strings.TrimSpace(keyComment.Peek()), pass)
						}).Style(s.Height(30), s.Padding(0, 12))
				})
			})
		}, func() {
			ui.Column().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
				settingsLabel(palette, "Test Connection", func() string {
					return "Verifies SSH authentication (ssh -T) using your active key configuration."
				})
				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8), s.Wrap(true)).Children(func() {
					ui.TextInput(sshHost).Placeholder("github.com").Label("SSH Test Host").Disabled(busy).
						Style(settingsInputStyle(palette, true), s.Grow(1), s.Basis(220), s.MinWidth(160))
					actionButton(palette, "Test", func() ButtonVariant { return BtnSecondary },
						func() bool { return busy() || strings.TrimSpace(sshHost.Get()) == "" || act.TestSSHConnection == nil }, func() {
							act.TestSSHConnection(strings.TrimSpace(sshHost.Peek()))
						}).Style(s.Height(32), s.Padding(0, 12))
				})
				ui.Dynamic(func() {
					st := read().AuthSettings
					if st.SSHStatus == "" {
						return
					}
					p := palette()
					ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8), s.Wrap(true)).Children(func() {
						if st.SSHTestResult != nil {
							if st.SSHTestResult.Authenticated {
								Badge(p, "Authenticated", p.HealthOK, p.HealthOK.Alpha(.12))
							} else {
								Badge(p, "Failed", p.Danger, p.DangerBg)
							}
						}
						col := p.Danger
						if st.SSHStatusOK {
							col = p.HealthOK
						}
						settingsCaption(palette, st.SSHStatus).Style(s.TextColor(col))
					})
				})
			})
		})
	}
}
