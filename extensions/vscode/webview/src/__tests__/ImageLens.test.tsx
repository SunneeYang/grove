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

  it('avoids center-clipping zoomed images by using flex-start containers with margin auto (F-20)', () => {
    const { container } = render(
      <ImageLens
        repoPath="/repos/grove"
        target={{ filePath: 'assets/big.png', staged: false }}
        image={{
          Old: { Format: 'png', Width: 2000, Height: 2000, ByteSize: 4096 },
          New: { Format: 'png', Width: 2000, Height: 2000, ByteSize: 4096 },
          OldUri: 'vscode-webview://old/big.png',
          NewUri: 'vscode-webview://new/big.png',
          DiffPNGUri: 'vscode-webview://diff/big.png',
        }}
      />,
    );

    fireEvent.click(screen.getByRole('button', { name: '100%' }));
    const boards = Array.from(container.querySelectorAll('.g-checkerboard')) as HTMLElement[];
    expect(boards).toHaveLength(2);
    for (const board of boards) {
      expect(board.style.alignItems).not.toBe('center');
      expect(board.style.justifyContent).not.toBe('center');
      const img = board.querySelector('img') as HTMLImageElement;
      expect(img.style.margin).toBe('auto');
    }

    fireEvent.click(screen.getByRole('tab', { name: 'Onion Skin' }));
    const onionBoard = container.querySelector('.g-checkerboard') as HTMLElement;
    expect(onionBoard.style.margin).toBe('auto');
    expect((onionBoard.parentElement as HTMLElement).style.alignItems).toBe('flex-start');

    fireEvent.click(screen.getByRole('button', { name: 'Fit' }));
    expect(onionBoard.style.maxHeight).toBe('100%');
    expect(onionBoard.style.position).toBe('');
    const baseImg = screen.getByAltText('Old image base') as HTMLImageElement;
    const overlayImg = screen.getByTestId('onion-overlay') as HTMLImageElement;
    const innerWrapper = baseImg.parentElement as HTMLElement;
    expect(innerWrapper).toBe(overlayImg.parentElement);
    expect(innerWrapper.parentElement).toBe(onionBoard);
    expect(innerWrapper.style.position).toBe('relative');
    expect(innerWrapper.style.padding).toBe('');
    expect(innerWrapper.style.maxWidth).toBe('100%');
    expect(innerWrapper.style.maxHeight).toBe('100%');
    expect(overlayImg.style.position).toBe('absolute');
    expect(overlayImg.style.top).toBe('0px');
    expect(overlayImg.style.left).toBe('0px');

    fireEvent.click(screen.getByRole('button', { name: '200%' }));
    expect(onionBoard.style.maxHeight).toBe('');
    expect(innerWrapper.style.maxHeight).toBe('');
    fireEvent.click(screen.getByRole('tab', { name: 'Pixel Diff' }));
    const pixelBoard = container.querySelector('.g-checkerboard') as HTMLElement;
    expect(pixelBoard.style.margin).toBe('auto');
    expect((pixelBoard.parentElement as HTMLElement).style.alignItems).toBe('flex-start');
  });

  it('keeps Onion Skin overlay relatively positioned when base image is absent (R-08)', () => {
    render(
      <ImageLens
        repoPath="/repos/grove"
        target={{ filePath: 'assets/added.png', staged: false }}
        image={{
          New: { Format: 'png', Width: 100, Height: 100, ByteSize: 1024 },
          NewUri: 'vscode-webview://new/added.png',
        }}
      />,
    );
    fireEvent.click(screen.getByRole('tab', { name: 'Onion Skin' }));
    const overlay = screen.getByTestId('onion-overlay') as HTMLImageElement;
    expect(overlay.style.position).toBe('relative');
  });
});
