import React from 'react';

export interface IconProps {
  size?: number;
  className?: string;
  title?: string;
}

function makeLineIcon(w: number, h: number, d: string) {
  return function LineIcon({ size, className, title }: IconProps) {
    const scale = size ? size / Math.max(w, h) : 1;
    return (
      <svg
        xmlns="http://www.w3.org/2000/svg"
        width={w * scale}
        height={h * scale}
        viewBox={`0 0 ${w} ${h}`}
        fill="none"
        stroke="currentColor"
        strokeWidth={1.25}
        strokeLinecap="round"
        strokeLinejoin="round"
        className={className}
        aria-hidden={title ? undefined : true}
        role={title ? 'img' : undefined}
      >
        {title ? <title>{title}</title> : null}
        <path d={d} />
      </svg>
    );
  };
}

// Exact 1.25px paths from cmd/grove-gui/views/icons.go
export const FetchIcon = makeLineIcon(
  12,
  12,
  'M6 1.3 V7.1 M3.8 5 L6 7.2 L8.2 5 M2 8.2 V10.5 H10 V8.2',
);
export const PullIcon = makeLineIcon(12, 12, 'M6 1.5 V10 M2.8 6.8 L6 10 L9.2 6.8');
export const PushIcon = makeLineIcon(12, 12, 'M6 10.5 V2 M2.8 5.2 L6 2 L9.2 5.2');
export const StashIcon = makeLineIcon(
  12,
  12,
  'M1 2 H11 V4.3 H1 Z M2.2 4.3 V10.4 H9.8 V4.3 M4.7 6.6 H7.3',
);
export const LocalChangesIcon = makeLineIcon(
  13,
  13,
  'M3 1 H7.5 L10.5 4 V12 H3 Z M7.5 1 V4 H10.5 M5.2 6.6 H8.2 M5.2 9.2 H8.2',
);
export const AllCommitsIcon = makeLineIcon(
  13,
  13,
  'M1 6.5 H4 M9 6.5 H12 M9 6.5 C9 9.8 4 9.8 4 6.5 C4 3.2 9 3.2 9 6.5 Z',
);
export const FolderIcon = makeLineIcon(
  13,
  12,
  'M1 3 Q1 2 2 2 H5 L6.5 3.7 H11 Q12 3.7 12 4.7 V9.5 Q12 10.5 11 10.5 H2 Q1 10.5 1 9.5 Z',
);
export const TagIcon = makeLineIcon(
  12,
  12,
  'M2 2 H6.2 L10.6 6.4 L6.4 10.6 L2 6.2 Z M4.5 4.5 V4.6',
);
export const IgnoreWhitespaceIcon = makeLineIcon(13, 13, 'M2.2 7.5 V9.6 H10.8 V7.5');
export const InvisiblesIcon = makeLineIcon(
  13,
  13,
  'M10.2 2.5 H6.2 C4.2 2.5 3.6 3.7 3.6 5 C3.6 6.3 4.2 7.5 6.2 7.5 H7.2 M7.2 2.5 V10.8 M9.6 2.5 V10.8',
);
export const WordWrapIcon = makeLineIcon(
  13,
  13,
  'M2 2.8 H11 M2 6.2 H8.6 A2 2 0 0 1 8.6 10.2 H5.6 M7.3 8.6 L5.6 10.2 L7.3 11.8',
);
export const ContextLessIcon = makeLineIcon(
  14,
  13,
  'M1.6 6.5 H5.6 M8 3 H12.4 M8 5.3 H12.4 M8 7.7 H12.4 M8 10 H12.4',
);
export const ContextMoreIcon = makeLineIcon(
  14,
  13,
  'M1.6 6.5 H5.6 M3.6 4.5 V8.5 M8 3 H12.4 M8 5.3 H12.4 M8 7.7 H12.4 M8 10 H12.4',
);
export const ContextFullIcon = makeLineIcon(
  14,
  13,
  'M3.6 2.4 V10.6 M1.9 4.1 L3.6 2.4 L5.3 4.1 M1.9 8.9 L3.6 10.6 L5.3 8.9 M8 3 H12.4 M8 5.3 H12.4 M8 7.7 H12.4 M8 10 H12.4',
);
export const SideBySideIcon = makeLineIcon(
  13,
  13,
  'M2 2.5 H11 V10.5 H2 Z M6.5 2.5 V10.5',
);
export const RailToggleIcon = makeLineIcon(
  13,
  13,
  'M2 2.5 H11 V10.5 H2 Z M5.2 2.5 V10.5',
);
export const SearchIcon = makeLineIcon(
  13,
  13,
  'M9 5.5 A3.5 3.5 0 1 1 2 5.5 A3.5 3.5 0 1 1 9 5.5 Z M8 8 L11.5 11.5',
);
export const CheckIcon = makeLineIcon(10, 10, 'M1.5 5.2 L3.8 7.5 L8.6 2.8');
export const CheckCircleIcon = makeLineIcon(
  13,
  13,
  'M6.5 1.5 A5 5 0 1 0 6.5 11.5 A5 5 0 1 0 6.5 1.5 M4.1 6.6 L5.8 8.3 L9.1 4.9',
);
export const CloseIcon = makeLineIcon(10, 10, 'M2 2 L8 8 M8 2 L2 8');
export const WarnTriangleIcon = makeLineIcon(
  12,
  12,
  'M6 1.5 L10.9 10.5 H1.1 Z M6 4.5 V7 M6 8.6 V8.7',
);
export const KeyIcon = makeLineIcon(
  12,
  12,
  'M6.2 6 A2.2 2.2 0 1 1 1.8 6 A2.2 2.2 0 1 1 6.2 6 M6.2 6 H10.8 V7.8 M8.8 6 V7.4',
);
export const HostMacIcon = makeLineIcon(13, 13, 'M2 3 H11 V9 H2 Z M1 10.5 H12');
export const HostWindowsIcon = makeLineIcon(
  13,
  13,
  'M2 2.5 H6 V6 H2 Z M7 2.5 H11 V6 H7 Z M2 7 H6 V10.5 H2 Z M7 7 H11 V10.5 H7 Z',
);
export const HostLinuxIcon = makeLineIcon(
  13,
  13,
  'M1.8 2.5 H11.2 V10.5 H1.8 Z M4 5.2 L5.8 6.7 L4 8.2 M6.8 8.2 H9',
);
export const RemoteGlobeIcon = makeLineIcon(
  13,
  13,
  'M6.5 1.5 A5 5 0 1 0 6.5 11.5 A5 5 0 1 0 6.5 1.5 M1.8 6.5 H11.2 M6.5 1.5 C8.2 3.2 8.2 9.8 6.5 11.5 C4.8 9.8 4.8 3.2 6.5 1.5',
);
export const CopyIcon = makeLineIcon(12, 12, 'M4.2 4.2 H10 V10 H4.2 Z M2 7.8 V2 H7.8');
export const ShieldCheckIcon = makeLineIcon(
  12,
  12,
  'M6 1.5 L10 3 V6.3 C10 8.6 8.2 10.1 6 10.8 C3.8 10.1 2 8.6 2 6.3 V3 Z M4.3 6.2 L5.6 7.5 L8 4.8',
);
export const LinkIcon = makeLineIcon(
  12,
  12,
  'M5 7.5 L7 5.5 M4.8 8.8 L3.6 10 A2 2 0 1 1 0.8 7.2 L2 6 M7.2 3.2 L8.4 2 A2 2 0 1 1 11.2 4.8 L10 6',
);
export const TrashIcon = makeLineIcon(
  12,
  12,
  'M2 3.4 H10 M4.4 3.4 V2.2 H7.6 V3.4 M3.2 3.4 L3.7 10.2 H8.3 L8.8 3.4 M5.1 5.5 V8.4 M6.9 5.5 V8.4',
);
export const ResetIcon = makeLineIcon(
  12,
  12,
  'M2.6 5.2 A4.2 4.2 0 1 1 3.2 8.7 M2.2 2.4 V5.4 H5.2',
);

// Additional utility icons from cmd/grove-gui/views/icons.go
export const ChevronDownIcon = makeLineIcon(10, 10, 'M2 3.5 L5 6.5 L8 3.5');
export const ChevronRightIcon = makeLineIcon(10, 10, 'M3.5 2 L6.5 5 L3.5 8');
export const ChevronUpDownIcon = makeLineIcon(
  10,
  12,
  'M2.5 4.2 L5 1.8 L7.5 4.2 M2.5 7.8 L5 10.2 L7.5 7.8',
);
export const RefreshIcon = makeLineIcon(
  13,
  13,
  'M11 5 A4.7 4.7 0 1 0 11 8.5 M11.3 1.8 V5.2 H7.9',
);
export const ExternalIcon = makeLineIcon(
  12,
  12,
  'M5 2 H1.7 V10.3 H10 V6.8 M7.1 1.6 H10.6 V5.1 M10.6 1.6 L5.6 6.6',
);
export const TreeViewIcon = makeLineIcon(
  12,
  12,
  'M1.5 2.5 H6.5 M3 2.5 V9.5 M3 6 H10.5 M3 9.5 H8.5',
);
export const FlatViewIcon = makeLineIcon(
  12,
  12,
  'M1.5 2.5 H10.5 M1.5 6 H10.5 M1.5 9.5 H10.5',
);
export const PlusIcon = makeLineIcon(10, 10, 'M5 2 V8 M2 5 H8');
export const MinusIcon = makeLineIcon(10, 10, 'M2 5 H8');
export const ArrowUpIcon = makeLineIcon(10, 10, 'M5 8 V2 M2.5 4.5 L5 2 L7.5 4.5');
export const ArrowDownIcon = makeLineIcon(10, 10, 'M5 2 V8 M2.5 5.5 L5 8 L7.5 5.5');
export const CompareIcon = makeLineIcon(
  12,
  12,
  'M2 4 H10 M7.5 1.8 L10 4 L7.5 6.2 M10 8 H2 M4.5 5.8 L2 8 L4.5 10.2',
);
export const MoreIcon = makeLineIcon(
  12,
  12,
  'M2.5 6 H2.6 M6 6 H6.1 M9.5 6 H9.6',
);
export const SettingsGearIcon = makeLineIcon(
  13,
  13,
  'M6.5 4.4 A2.1 2.1 0 1 0 6.5 8.6 A2.1 2.1 0 1 0 6.5 4.4 M6.5 1.4 V2.8 M6.5 10.2 V11.6 M1.4 6.5 H2.8 M10.2 6.5 H11.6 M2.9 2.9 L3.9 3.9 M9.1 9.1 L10.1 10.1 M10.1 2.9 L9.1 3.9 M3.9 9.1 L2.9 10.1',
);
export const SlidersIcon = makeLineIcon(
  13,
  13,
  'M2 3.5 H5 M8 3.5 H11 M6.5 2 V5 M2 9.5 H8 M11 9.5 H11.2 M9.5 8 V11',
);
export const ActivityIcon = makeLineIcon(
  13,
  13,
  'M1.5 6.8 H3.8 L5.3 2.8 L7.7 10.2 L9.2 6.8 H11.5',
);

// Exact branchIconSVG from cmd/grove-gui/views/icons.go
export function BranchIcon({ size = 12, className, title }: IconProps) {
  const scale = size / 11;
  return (
    <svg
      xmlns="http://www.w3.org/2000/svg"
      width={11 * scale}
      height={10 * scale}
      viewBox="0 0 11 10"
      className={className}
      aria-hidden={title ? undefined : true}
      role={title ? 'img' : undefined}
    >
      {title ? <title>{title}</title> : null}
      <path
        d="M3 2 V8 M3 6 C3 4 8 5 8 2"
        fill="none"
        stroke="currentColor"
        strokeWidth={1.25}
        strokeLinecap="round"
      />
      <circle cx="3" cy="2" r="1.1" fill="currentColor" />
      <circle cx="3" cy="8" r="1.1" fill="currentColor" />
      <circle cx="8" cy="2" r="1.1" fill="currentColor" />
    </svg>
  );
}

// Exact vecMerge geometry from cmd/grove-gui/views/icons.go
export function MergeIcon({ size = 13, className, title }: IconProps) {
  return (
    <svg
      xmlns="http://www.w3.org/2000/svg"
      width={size}
      height={size}
      viewBox="0 0 13 13"
      className={className}
      aria-hidden={title ? undefined : true}
      role={title ? 'img' : undefined}
    >
      {title ? <title>{title}</title> : null}
      <path
        d="M3.5 2.5 L3.5 10.5 M9.5 9.5 C9.5 5.5 3.5 6.2 3.5 2.5"
        fill="none"
        stroke="currentColor"
        strokeWidth={1.25}
        strokeLinecap="round"
        strokeLinejoin="round"
      />
      <circle cx="3.5" cy="2.5" r="1.25" fill="currentColor" />
      <circle cx="3.5" cy="10.5" r="1.25" fill="currentColor" />
      <circle cx="9.5" cy="9.5" r="1.25" fill="currentColor" />
    </svg>
  );
}

// Exact vecRebase geometry from cmd/grove-gui/views/icons.go
export function RebaseIcon({ size = 13, className, title }: IconProps) {
  return (
    <svg
      xmlns="http://www.w3.org/2000/svg"
      width={size}
      height={size}
      viewBox="0 0 13 13"
      className={className}
      aria-hidden={title ? undefined : true}
      role={title ? 'img' : undefined}
    >
      {title ? <title>{title}</title> : null}
      <path
        d="M3.5 2.5 L3.5 10.5 M9.5 9.5 C10.5 6.5 9.2 3.8 6.2 2.8 M7.8 1.8 L5.9 2.7 L7.0 4.4"
        fill="none"
        stroke="currentColor"
        strokeWidth={1.25}
        strokeLinecap="round"
        strokeLinejoin="round"
      />
      <circle cx="3.5" cy="2.5" r="1.15" fill="currentColor" />
      <circle cx="3.5" cy="6.5" r="1.15" fill="currentColor" />
      <circle cx="3.5" cy="10.5" r="1.15" fill="currentColor" />
      <circle cx="9.5" cy="9.5" r="1.15" fill="currentColor" />
    </svg>
  );
}

// Authentic Twin-Pine + Sun brand emblem from assets/icon/Grove.svg
export function GroveLogo({ size = 16, className, title = 'Grove' }: IconProps) {
  const uid = React.useId().replace(/:/g, '');
  const maskId = `grove-cutout-${uid}`;
  return (
    <svg
      xmlns="http://www.w3.org/2000/svg"
      width={size}
      height={size}
      viewBox="100 100 824 824"
      fill="none"
      className={className}
      role="img"
      aria-label={title}
    >
      <defs>
        <mask id={maskId} maskUnits="userSpaceOnUse" x="100" y="100" width="824" height="824">
          <rect x="100" y="100" width="824" height="824" fill="#FFFFFF" />
          <path
            d="M 398 222 C 413 222 423 246 431 270 L 546 610 C 559 646 540 656 508 656 L 288 656 C 256 656 237 646 250 610 L 365 270 C 373 246 383 222 398 222 Z"
            fill="#000000"
            stroke="#000000"
            strokeWidth="56"
            strokeLinejoin="round"
          />
        </mask>
      </defs>
      <circle cx="696" cy="262" r="50" fill="#FBBF24" />
      <g mask={`url(#${maskId})`}>
        <path
          d="M 650 336 C 663 336 671 356 679 378 L 770 612 C 782 644 764 656 734 656 L 566 656 C 536 656 518 644 530 612 L 621 378 C 629 356 637 336 650 336 Z"
          fill="var(--g-pine)"
          fillOpacity="0.65"
        />
        <rect x="614" y="624" width="72" height="136" rx="18" fill="var(--g-pine)" fillOpacity="0.65" />
      </g>
      <path
        d="M 398 222 C 413 222 423 246 431 270 L 546 610 C 559 646 540 656 508 656 L 288 656 C 256 656 237 646 250 610 L 365 270 C 373 246 383 222 398 222 Z"
        fill="var(--g-pine)"
      />
      <rect x="356" y="624" width="84" height="136" rx="20" fill="var(--g-pine)" />
      <rect x="260" y="728" width="504" height="64" rx="32" fill="var(--g-pine)" />
    </svg>
  );
}

// Re-export short aliases matching task spec names
export {
  FetchIcon as Fetch,
  PullIcon as Pull,
  PushIcon as Push,
  StashIcon as Stash,
  LocalChangesIcon as LocalChanges,
  AllCommitsIcon as AllCommits,
  BranchIcon as Branch,
  FolderIcon as Folder,
  TagIcon as Tag,
  MergeIcon as Merge,
  RebaseIcon as Rebase,
  IgnoreWhitespaceIcon as IgnoreWhitespace,
  InvisiblesIcon as Invisibles,
  WordWrapIcon as WordWrap,
  ContextLessIcon as ContextLess,
  ContextMoreIcon as ContextMore,
  ContextFullIcon as ContextFull,
  SideBySideIcon as SideBySide,
  RailToggleIcon as RailToggle,
  SearchIcon as Search,
  CheckIcon as Check,
  CloseIcon as Close,
  WarnTriangleIcon as WarnTriangle,
  KeyIcon as Key,
  TrashIcon as Trash,
  ResetIcon as Reset,
};
