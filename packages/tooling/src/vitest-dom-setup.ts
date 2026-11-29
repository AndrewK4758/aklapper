import { createElement, forwardRef, type HTMLAttributes, type ReactNode } from 'react';
import { vi } from 'vitest';

interface ScrollAreaPartProps extends Omit<HTMLAttributes<HTMLDivElement>, 'className'> {
  readonly className?: string | ((state: Record<string, unknown>) => string | undefined);
  readonly children?: ReactNode;
  readonly orientation?: 'horizontal' | 'vertical';
  readonly keepMounted?: boolean;
}

function createScrollAreaPart(displayName: string) {
  const Part = forwardRef<HTMLDivElement, ScrollAreaPartProps>(
    ({ className, orientation, keepMounted: _keepMounted, ...rest }, ref) => {
      const resolvedClassName = typeof className === 'function' ? className({}) : className;
      return createElement('div', {
        ...rest,
        ref,
        className: resolvedClassName,
        ...(orientation ? { 'data-orientation': orientation } : {}),
      });
    },
  );
  Part.displayName = displayName;
  return Part;
}

// Base UI's ScrollArea.Viewport schedules `queueMicrotask(computeThumbPosition)` inside
// `useLayoutEffect` to measure layout geometry. In layout-less jsdom unit tests, that
// microtask fires after synchronous `render()` exits React's `act()` scope and mutates
// ScrollAreaRoot state. Provide a semantic DOM passthrough in jsdom (Playwright E2E runs
// the real Base UI ScrollArea in real browsers).
vi.mock('@base-ui/react/scroll-area', () => ({
  ScrollArea: {
    Root: createScrollAreaPart('ScrollArea.Root'),
    Viewport: createScrollAreaPart('ScrollArea.Viewport'),
    Content: createScrollAreaPart('ScrollArea.Content'),
    Scrollbar: createScrollAreaPart('ScrollArea.Scrollbar'),
    Thumb: createScrollAreaPart('ScrollArea.Thumb'),
    Corner: createScrollAreaPart('ScrollArea.Corner'),
  },
}));
