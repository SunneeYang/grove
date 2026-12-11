import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { describe, expect, it, vi } from 'vitest';
import { ImageLens } from '../lenses/ImageLens';
import type { HostToWebviewMessage, WebviewToHostMessage } from '../types';

describe('ImageLens', () => {
  it('updates Onion Skin overlay opacity directly via DOM ref and lazy-triggers diff.computePixel', async () => {
    const rpcCalls: Array<{ method: string; params?: Record<string, unknown> }> = [];
    window.acquireVsCodeApi = () => ({
      postMessage: vi.fn((msg: WebviewToHostMessage) => {
        if (msg.type === 'rpc') {
          rpcCalls.push({ method: msg.method, params: msg.params });
          if (msg.method === 'diff.computePixel') {
            queueMicrotask(() => {
              window.dispatchEvent(
                new MessageEvent('message', {
                  data: {
                    type: 'rpcResult',
                    id: msg.id,
                    result: {
                      DiffPNGUri: 'vscode-webview://diff/pixel.png',
                      ChangedPixels: 420,
                      TotalPixels: 10000,
                      ChangedPercent: 4.2,
                    },
                  } satisfies HostToWebviewMessage,
                }),
              );
            });
          }
        }
      }),
      getState: () => undefined,
      setState: () => {},
    });

    render(
      <ImageLens
        repoPath="/repos/grove"
        target={{ filePath: 'assets/sprite.png', staged: false }}
        image={{
          Old: { Format: 'png', Width: 100, Height: 100, ByteSize: 2048 },
          New: { Format: 'png', Width: 100, Height: 100, ByteSize: 2300 },
          OldUri: 'vscode-webview://old/sprite.png',
          NewUri: 'vscode-webview://new/sprite.png',
        }}
      />,
    );

    // No pixel diff RPC on initial Side-by-Side render
    expect(rpcCalls).toHaveLength(0);

    // Switch to Onion Skin and move opacity slider
    fireEvent.click(screen.getByRole('tab', { name: 'Onion Skin' }));
    const overlay = screen.getByTestId('onion-overlay') as HTMLImageElement;
    const slider = screen.getByLabelText('Onion skin opacity') as HTMLInputElement;

    fireEvent.input(slider, { target: { value: '80' } });
    expect(overlay.style.opacity).toBe('0.8');

    // Switch to Pixel Diff -> triggers lazy diff.computePixel RPC
    fireEvent.click(screen.getByRole('tab', { name: 'Pixel Diff' }));
    await waitFor(() => {
      expect(rpcCalls.some((c) => c.method === 'diff.computePixel')).toBe(true);
      expect(screen.getByText(/4\.20% changed/i)).toBeTruthy();
      expect(screen.getByAltText('Pixel diff heatmap').getAttribute('src')).toBe(
        'vscode-webview://diff/pixel.png',
      );
    });
  });
});
