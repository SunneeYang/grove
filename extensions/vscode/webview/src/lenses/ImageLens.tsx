import { useEffect, useRef, useState } from 'react';
import { formatBytes, type DiffTarget, type ImageDiff } from '../types';
import { isAbortError, rpc } from '../vscodeApi';

export interface ImageLensProps {
  repoPath: string;
  target: DiffTarget;
  image: ImageDiff;
}

type ImageMode = 'sideBySide' | 'onion' | 'pixel';
type ZoomMode = 'fit' | '100' | '200';

export function ImageLens({ repoPath, target, image }: ImageLensProps) {
  const [mode, setMode] = useState<ImageMode>('sideBySide');
  const [zoom, setZoom] = useState<ZoomMode>('fit');
  const [pixelData, setPixelData] = useState<{
    diffUri?: string;
    changedPercent?: number;
    changedPixels?: number;
    totalPixels?: number;
    loading: boolean;
    error?: string;
  }>({
    diffUri: image.DiffPNGUri,
    changedPercent: image.ChangedPercent,
    changedPixels: image.ChangedPixels,
    totalPixels: image.TotalPixels,
    loading: false,
  });

  // Direct DOM refs for 120fps Onion Skin slider drag (zero React re-renders)
  const overlayRef = useRef<HTMLImageElement>(null);
  const opacityLabelRef = useRef<HTMLSpanElement>(null);
  const sliderRef = useRef<HTMLInputElement>(null);
  const pixelAbortRef = useRef<AbortController | null>(null);

  useEffect(() => {
    setPixelData({
      diffUri: image.DiffPNGUri,
      changedPercent: image.ChangedPercent,
      changedPixels: image.ChangedPixels,
      totalPixels: image.TotalPixels,
      loading: false,
    });
    return () => {
      pixelAbortRef.current?.abort();
    };
  }, [image]);

  function applyOnionOpacity(pct: number) {
    const clamped = Math.max(0, Math.min(100, pct));
    if (overlayRef.current) {
      overlayRef.current.style.opacity = String(clamped / 100);
    }
    if (opacityLabelRef.current) {
      opacityLabelRef.current.textContent = `${clamped}%`;
    }
    if (sliderRef.current && sliderRef.current.value !== String(clamped)) {
      sliderRef.current.value = String(clamped);
    }
  }

  async function selectPixelMode() {
    setMode('pixel');
    if (pixelData.diffUri || pixelData.loading) return;
    pixelAbortRef.current?.abort();
    const ctrl = new AbortController();
    pixelAbortRef.current = ctrl;
    setPixelData((prev) => ({ ...prev, loading: true, error: undefined }));
    try {
      const kind = target.stashRef
        ? 'stash'
        : target.refA && target.refB
          ? 'range'
          : target.commitHash
            ? 'commit'
            : 'working';
      const res = await rpc<
        ImageDiff & {
          diffPngUri?: string;
          diffPngPath?: string;
          changedPercent?: number;
          changedPixels?: number;
          totalPixels?: number;
          error?: string;
        }
      >(
        'diff.computePixel',
        {
          repoPath,
          path: target.filePath,
          kind,
          staged: target.staged,
          commitHash: target.commitHash,
          refA: target.refA,
          refB: target.refB,
          stashRef: target.stashRef,
        },
        ctrl.signal,
      );
      setPixelData({
        diffUri: res.diffPngUri ?? res.DiffPNGUri,
        changedPercent: res.changedPercent ?? res.ChangedPercent,
        changedPixels: res.changedPixels ?? res.ChangedPixels,
        totalPixels: res.totalPixels ?? res.TotalPixels,
        loading: false,
        error: res.error ?? res.Error,
      });
    } catch (err) {
      if (isAbortError(err)) return;
      setPixelData((prev) => ({
        ...prev,
        loading: false,
        error: err instanceof Error ? err.message : String(err),
      }));
    }
  }

  if (image.Error) {
    return (
      <div className="g-empty">
        <strong>Image diff unavailable</strong>
        <span>{image.Error}</span>
      </div>
    );
  }

  if (image.TooLarge) {
    return (
      <div className="g-empty">
        <strong>Image exceeds 16 MiB preview limit</strong>
        <span>Use native editor to inspect this asset.</span>
      </div>
    );
  }

  const imgStyle: React.CSSProperties =
    zoom === 'fit'
      ? { maxWidth: '100%', maxHeight: '100%', objectFit: 'contain', display: 'block' }
      : zoom === '100'
        ? { width: 'auto', height: 'auto', maxWidth: 'none', display: 'block' }
        : {
            width: 'auto',
            height: 'auto',
            maxWidth: 'none',
            transform: 'scale(2)',
            transformOrigin: 'top left',
            imageRendering: 'pixelated',
            display: 'block',
          };

  return (
    <div style={{ flex: 1, minHeight: 0, display: 'flex', flexDirection: 'column' }}>
      <div className="g-lens-bar" role="toolbar" aria-label="Image diff controls">
        <div className="g-segmented" role="tablist" aria-label="Image diff mode">
          <button
            type="button"
            role="tab"
            aria-selected={mode === 'sideBySide'}
            className={mode === 'sideBySide' ? 'is-active' : ''}
            onClick={() => setMode('sideBySide')}
          >
            Side-by-Side
          </button>
          <button
            type="button"
            role="tab"
            aria-selected={mode === 'onion'}
            className={mode === 'onion' ? 'is-active' : ''}
            onClick={() => setMode('onion')}
          >
            Onion Skin
          </button>
          <button
            type="button"
            role="tab"
            aria-selected={mode === 'pixel'}
            className={mode === 'pixel' ? 'is-active' : ''}
            onClick={selectPixelMode}
          >
            Pixel Diff
          </button>
        </div>

        <div className="g-toolbar-group" style={{ gap: 8 }}>
          {mode === 'onion' ? (
            <label style={{ display: 'inline-flex', alignItems: 'center', gap: 6, fontSize: 11 }}>
              <span style={{ color: 'var(--g-fg-2)' }}>Opacity</span>
              <input
                ref={sliderRef}
                type="range"
                aria-label="Onion skin opacity"
                min={0}
                max={100}
                defaultValue={50}
                onInput={(e) => applyOnionOpacity(Number((e.target as HTMLInputElement).value))}
                onKeyDown={(e) => {
                  const cur = Number(sliderRef.current?.value ?? 50);
                  if (e.key === 'ArrowLeft') {
                    e.preventDefault();
                    applyOnionOpacity(cur - 5);
                  } else if (e.key === 'ArrowRight') {
                    e.preventDefault();
                    applyOnionOpacity(cur + 5);
                  }
                }}
                style={{ width: 110, accentColor: 'var(--g-pine)' }}
              />
              <span ref={opacityLabelRef} className="g-mono" style={{ minWidth: 32 }}>
                50%
              </span>
            </label>
          ) : null}

          {mode === 'pixel' && pixelData.changedPercent !== undefined ? (
            <span className="g-badge g-badge--mod g-mono">
              {pixelData.changedPercent.toFixed(2)}% changed
              {pixelData.changedPixels !== undefined && pixelData.totalPixels
                ? ` (${pixelData.changedPixels.toLocaleString()} / ${pixelData.totalPixels.toLocaleString()} px)`
                : ''}
            </span>
          ) : null}

          <div className="g-segmented" role="group" aria-label="Image zoom">
            {(['fit', '100', '200'] as const).map((z) => (
              <button
                key={z}
                type="button"
                className={zoom === z ? 'is-active' : ''}
                onClick={() => setZoom(z)}
              >
                {z === 'fit' ? 'Fit' : `${z}%`}
              </button>
            ))}
          </div>
        </div>
      </div>

      {/* Canvas */}
      <div style={{ flex: 1, minHeight: 0, overflow: 'auto', padding: 14 }}>
        {mode === 'sideBySide' ? (
          <div style={{ display: 'grid', gridTemplateColumns: '1fr 1fr', gap: 14, height: '100%' }}>
            <div style={{ display: 'flex', flexDirection: 'column', gap: 6, minWidth: 0 }}>
              <div style={{ display: 'flex', justifyContent: 'space-between', fontSize: 11, color: 'var(--g-fg-2)' }}>
                <span>Before</span>
                {image.Old ? (
                  <span className="g-mono">
                    {image.Old.Width}×{image.Old.Height} · {formatBytes(image.Old.ByteSize)}
                  </span>
                ) : null}
              </div>
              <div
                className="g-checkerboard"
                style={{
                  flex: 1,
                  minHeight: 160,
                  display: 'flex',
                  alignItems: 'flex-start',
                  justifyContent: 'flex-start',
                  overflow: 'auto',
                  padding: 8,
                }}
              >
                {image.OldUri ? (
                  <img src={image.OldUri} alt="Old image version" style={{ ...imgStyle, margin: 'auto' }} />
                ) : (
                  <span style={{ color: 'var(--g-fg-3)', margin: 'auto' }}>No previous image</span>
                )}
              </div>
            </div>

            <div style={{ display: 'flex', flexDirection: 'column', gap: 6, minWidth: 0 }}>
              <div style={{ display: 'flex', justifyContent: 'space-between', fontSize: 11, color: 'var(--g-fg-2)' }}>
                <span>After</span>
                {image.New ? (
                  <span className="g-mono">
                    {image.New.Width}×{image.New.Height} · {formatBytes(image.New.ByteSize)}
                  </span>
                ) : null}
              </div>
              <div
                className="g-checkerboard"
                style={{
                  flex: 1,
                  minHeight: 160,
                  display: 'flex',
                  alignItems: 'flex-start',
                  justifyContent: 'flex-start',
                  overflow: 'auto',
                  padding: 8,
                }}
              >
                {image.NewUri ? (
                  <img src={image.NewUri} alt="New image version" style={{ ...imgStyle, margin: 'auto' }} />
                ) : (
                  <span style={{ color: 'var(--g-fg-3)', margin: 'auto' }}>Image deleted</span>
                )}
              </div>
            </div>
          </div>
        ) : mode === 'onion' ? (
          <div
            style={{
              display: 'flex',
              flexDirection: 'column',
              alignItems: 'flex-start',
              minHeight: '100%',
              ...(zoom === 'fit' ? { height: '100%' } : {}),
              gap: 8,
            }}
          >
            <div
              className="g-checkerboard"
              style={{
                display: 'inline-flex',
                padding: 8,
                margin: 'auto',
                ...(zoom === 'fit'
                  ? { maxWidth: '100%', maxHeight: '100%', minWidth: 0, minHeight: 0 }
                  : {}),
              }}
            >
              <div
                style={{
                  position: 'relative',
                  display: 'inline-flex',
                  ...(zoom === 'fit'
                    ? { maxWidth: '100%', maxHeight: '100%', minWidth: 0, minHeight: 0 }
                    : {}),
                }}
              >
                {image.OldUri ? (
                  <img src={image.OldUri} alt="Old image base" style={imgStyle} />
                ) : null}
                {image.NewUri ? (
                  <img
                    ref={overlayRef}
                    src={image.NewUri}
                    alt="New image onion overlay"
                    data-testid="onion-overlay"
                    style={{
                      ...imgStyle,
                      ...(image.OldUri
                        ? { position: 'absolute', top: 0, left: 0 }
                        : { position: 'relative' }),
                      opacity: 0.5,
                    }}
                  />
                ) : null}
              </div>
            </div>
          </div>
        ) : (
          <div style={{ display: 'flex', flexDirection: 'column', alignItems: 'flex-start', minHeight: '100%', gap: 8 }}>
            {pixelData.loading ? (
              <div className="g-empty" style={{ alignSelf: 'stretch' }}>Computing pixel diff...</div>
            ) : pixelData.error ? (
              <div className="g-empty" style={{ alignSelf: 'stretch' }}>{pixelData.error}</div>
            ) : pixelData.diffUri ? (
              <div className="g-checkerboard" style={{ padding: 8, display: 'inline-block', margin: 'auto' }}>
                <img src={pixelData.diffUri} alt="Pixel diff heatmap" style={imgStyle} />
              </div>
            ) : (
              <div className="g-empty" style={{ alignSelf: 'stretch' }}>No pixel diff image returned.</div>
            )}
          </div>
        )}
      </div>
    </div>
  );
}
