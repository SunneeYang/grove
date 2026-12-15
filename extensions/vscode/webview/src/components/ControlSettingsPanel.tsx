import { useEffect, useState } from 'react';
import { CloseIcon, GroveLogo, KeyIcon, RemoteGlobeIcon } from '../icons/GroveIcons';
import { AuthSettingsView } from './AuthSettingsView';
import { RemoteSettingsView } from './RemoteSettingsView';

export type ControlSettingsTab = 'remote' | 'auth';

export interface ControlSettingsPanelProps {
  initialTab: ControlSettingsTab;
  onClose?: () => void;
}

export function ControlSettingsPanel({ initialTab, onClose }: ControlSettingsPanelProps) {
  const [activeTab, setActiveTab] = useState<ControlSettingsTab>(initialTab);

  useEffect(() => {
    setActiveTab(initialTab);
  }, [initialTab]);

  return (
    <div className="g-settings-page">
      <div className="g-settings-container">
        <div className="g-settings-header">
          <div className="g-settings-title">
            {activeTab === 'remote' ? <RemoteGlobeIcon size={15} /> : <KeyIcon size={15} />}
            <h1>
              {activeTab === 'remote'
                ? 'Grove: Remote Computers & Access'
                : 'Grove: Git & Auth'}
            </h1>
          </div>
          {onClose ? (
            <button
              type="button"
              className="g-icon-btn"
              aria-label={activeTab === 'remote' ? 'Close Remote Settings' : 'Close Git & Auth'}
              onClick={onClose}
            >
              <CloseIcon size={11} />
            </button>
          ) : null}
        </div>

        <div className="g-settings-tabs" role="tablist" aria-label="Control settings">
          <button
            type="button"
            role="tab"
            aria-selected={activeTab === 'remote'}
            className={activeTab === 'remote' ? 'is-active' : ''}
            onClick={() => setActiveTab('remote')}
          >
            <RemoteGlobeIcon size={12} />
            <span>Hosts &amp; Sharing</span>
          </button>
          <button
            type="button"
            role="tab"
            aria-selected={activeTab === 'auth'}
            className={activeTab === 'auth' ? 'is-active' : ''}
            onClick={() => setActiveTab('auth')}
          >
            <KeyIcon size={12} />
            <span>Git &amp; Auth</span>
          </button>
        </div>

        <div role="tabpanel" aria-label={activeTab === 'remote' ? 'Hosts & Sharing' : 'Git & Auth'}>
          {activeTab === 'remote' ? <RemoteSettingsView embedded /> : <AuthSettingsView embedded />}
        </div>

        <footer
          style={{
            marginTop: 20,
            paddingTop: 12,
            borderTop: '1px solid var(--g-border)',
            display: 'flex',
            alignItems: 'center',
            justifyContent: 'space-between',
            gap: 12,
            fontSize: 11,
            color: 'var(--g-fg-3)',
          }}
        >
          <span style={{ display: 'inline-flex', alignItems: 'center', gap: 6 }}>
            <GroveLogo size={13} />
            <span>Grove for VS Code</span>
          </span>
          <span style={{ display: 'inline-flex', alignItems: 'center', gap: 10 }}>
            <a
              href="https://marketplace.visualstudio.com/items?itemName=sunneeyang.grove-git&ssr=false#review-details"
              target="_blank"
              rel="noreferrer"
              style={{ color: 'var(--g-fg-2)', textDecoration: 'none' }}
            >
              Rate on Marketplace
            </a>
            <span aria-hidden="true">·</span>
            <a
              href="https://github.com/SunneeYang/grove"
              target="_blank"
              rel="noreferrer"
              style={{ color: 'var(--g-fg-2)', textDecoration: 'none' }}
            >
              ★ Star on GitHub
            </a>
          </span>
        </footer>
      </div>
    </div>
  );
}
