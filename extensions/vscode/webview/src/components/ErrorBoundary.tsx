import { Component, type ErrorInfo, type ReactNode } from 'react';
import { WarnTriangleIcon } from '../icons/GroveIcons';

export interface ErrorBoundaryProps {
  children: ReactNode;
  title?: string;
  onClose?: () => void;
  onReset?: () => void;
  resetKey?: string;
}

interface ErrorBoundaryState {
  error: Error | null;
}

export class ErrorBoundary extends Component<ErrorBoundaryProps, ErrorBoundaryState> {
  state: ErrorBoundaryState = { error: null };

  static getDerivedStateFromError(error: Error): ErrorBoundaryState {
    return { error };
  }

  componentDidCatch(error: Error, info: ErrorInfo): void {
    console.error('[Grove ErrorBoundary]', error, info);
  }

  componentDidUpdate(prevProps: ErrorBoundaryProps): void {
    if (this.state.error && prevProps.resetKey !== this.props.resetKey) {
      this.setState({ error: null });
    }
  }

  private handleRetry = (): void => {
    this.props.onReset?.();
    this.setState({ error: null });
  };

  render(): ReactNode {
    const { error } = this.state;
    if (!error) return this.props.children;
    return (
      <div className="g-empty" role="alert">
        <WarnTriangleIcon size={20} />
        <strong style={{ fontSize: 13 }}>{this.props.title ?? 'Something went wrong'}</strong>
        <span
          className="g-mono"
          style={{ fontSize: 11.5, color: 'var(--g-fg-3)', maxWidth: 460, wordBreak: 'break-word' }}
        >
          {error.message || String(error)}
        </span>
        <div style={{ display: 'flex', gap: 8 }}>
          <button type="button" className="g-btn-primary" onClick={this.handleRetry}>
            Retry
          </button>
          {this.props.onClose ? (
            <button type="button" className="g-btn-secondary" onClick={this.props.onClose}>
              Close
            </button>
          ) : null}
        </div>
      </div>
    );
  }
}
