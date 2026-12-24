import { useCallback, useEffect, useState, type MouseEvent as ReactMouseEvent } from 'react';

export type WindowResizeEdge = 'n' | 's' | 'e' | 'w' | 'ne' | 'nw' | 'se' | 'sw';

export type NativeWindowCommand =
  | 'drag'
  | 'minimize'
  | 'toggle_maximize'
  | 'close'
  | 'query_state'
  | 'resize';

export interface NativeWindowStateDetail {
  maximized?: boolean;
}

declare global {
  interface Window {
    __STARLINE_NATIVE_WINDOW__?: boolean;
    chrome?: {
      webview?: {
        postMessage: (message: string) => void;
      };
    };
  }
}

const INTERACTIVE_SELECTOR =
  'button, a, input, select, textarea, [role="switch"], [role="radio"], [role="combobox"], [data-no-drag]';

function isNativeWindowQueryEnabled(): boolean {
  if (typeof window === 'undefined') return false;
  try {
    return new URLSearchParams(window.location.search).get('native-window') === '1';
  } catch {
    return false;
  }
}

export function isNativeWindow(): boolean {
  if (typeof window === 'undefined') return false;
  return window.__STARLINE_NATIVE_WINDOW__ === true || isNativeWindowQueryEnabled();
}

function postNativeWindowMessage(cmd: NativeWindowCommand, edge?: WindowResizeEdge): void {
  if (typeof window === 'undefined') return;
  const postMessage = window.chrome?.webview?.postMessage;
  if (typeof postMessage !== 'function') return;
  const payload = edge ? { cmd, edge } : { cmd };
  postMessage(JSON.stringify(payload));
}

function isInteractiveTarget(target: EventTarget | null): boolean {
  if (!(target instanceof Element)) return false;
  return Boolean(target.closest(INTERACTIVE_SELECTOR));
}

export function handleDragMouseDown(
  e: Pick<ReactMouseEvent<HTMLElement> | MouseEvent, 'button' | 'target'> & { detail?: number },
): void {
  if (!isNativeWindow()) return;
  if (e.button !== 0 || e.detail === 2) return;
  if (isInteractiveTarget(e.target)) return;
  postNativeWindowMessage('drag');
}

export function handleDragDoubleClick(
  e: Pick<ReactMouseEvent<HTMLElement> | MouseEvent, 'button' | 'target'>,
): void {
  if (!isNativeWindow()) return;
  if (e.button !== 0) return;
  if (isInteractiveTarget(e.target)) return;
  postNativeWindowMessage('toggle_maximize');
}

export interface NativeWindowApi {
  isNative: boolean;
  maximized: boolean;
  startDrag: () => void;
  toggleMaximize: () => void;
  minimize: () => void;
  closeToTray: () => void;
  startResize: (edge: WindowResizeEdge) => void;
}

export function useNativeWindow(): NativeWindowApi {
  const [isNative, setIsNative] = useState<boolean>(() => isNativeWindow());
  const [maximized, setMaximized] = useState<boolean>(false);

  useEffect(() => {
    const detected = isNativeWindow();
    setIsNative(detected);
    if (!detected) return;

    const handleStateEvent = (event: Event) => {
      const detail = (event as CustomEvent<NativeWindowStateDetail>).detail;
      if (typeof detail?.maximized === 'boolean') {
        setMaximized(detail.maximized);
      }
    };

    window.addEventListener('starline:window-state', handleStateEvent);
    postNativeWindowMessage('query_state');

    return () => {
      window.removeEventListener('starline:window-state', handleStateEvent);
    };
  }, []);

  const startDrag = useCallback(() => {
    if (!isNative) return;
    postNativeWindowMessage('drag');
  }, [isNative]);

  const toggleMaximize = useCallback(() => {
    if (!isNative) return;
    postNativeWindowMessage('toggle_maximize');
  }, [isNative]);

  const minimize = useCallback(() => {
    if (!isNative) return;
    postNativeWindowMessage('minimize');
  }, [isNative]);

  const closeToTray = useCallback(() => {
    if (!isNative) return;
    postNativeWindowMessage('close');
  }, [isNative]);

  const startResize = useCallback(
    (edge: WindowResizeEdge) => {
      if (!isNative) return;
      postNativeWindowMessage('resize', edge);
    },
    [isNative],
  );

  return {
    isNative,
    maximized,
    startDrag,
    toggleMaximize,
    minimize,
    closeToTray,
    startResize,
  };
}
