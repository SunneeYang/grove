import { StrictMode } from 'react';
import { createRoot } from 'react-dom/client';
import './tokens.css';
import { App } from './App';
import { ErrorBoundary } from './components/ErrorBoundary';
import { resetWorkbenchStore } from './store/useWorkbenchStore';

const rootEl = document.getElementById('root');
if (rootEl) {
  createRoot(rootEl).render(
    <StrictMode>
      <ErrorBoundary onReset={() => resetWorkbenchStore()}>
        <App />
      </ErrorBoundary>
    </StrictMode>,
  );
}
