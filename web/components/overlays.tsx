'use client';

import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useId,
  useMemo,
  useRef,
  useState,
  type ReactNode,
} from 'react';
import { createPortal } from 'react-dom';
import { ApiError, errorMessage } from '@/lib/api';
import { Button, CopyButton, Marker } from './ui';
import { IconCheck, IconInfo, IconX } from './icons';

const FOCUSABLE_SELECTOR = [
  'a[href]',
  'area[href]',
  'button:not([disabled])',
  'input:not([disabled]):not([type="hidden"])',
  'select:not([disabled])',
  'textarea:not([disabled])',
  '[tabindex]:not([tabindex="-1"])',
].join(',');

/**
 * Open dialogs form a stack (for example, a confirm dialog over the incident
 * drawer). Only the topmost dialog handles Escape and Tab so a nested dialog
 * never closes or traps focus for the one underneath it.
 */
const dialogStack: symbol[] = [];

function isTopDialog(id: symbol): boolean {
  return dialogStack[dialogStack.length - 1] === id;
}

/**
 * Shared dialog behavior: moves focus inside, traps Tab, closes on Escape,
 * locks body scroll while open, and restores focus when closed.
 */
function useDialogBehavior(open: boolean, onClose: () => void) {
  const panelRef = useRef<HTMLDivElement | null>(null);
  const onCloseRef = useRef(onClose);
  const [dialogId] = useState<symbol>(() => Symbol('dialog'));

  useEffect(() => {
    onCloseRef.current = onClose;
  }, [onClose]);

  useEffect(() => {
    if (!open) return;
    const panel = panelRef.current;
    if (!panel) return;

    dialogStack.push(dialogId);

    // Mark the rest of the page inert so pointer, keyboard, and assistive
    // technology focus cannot reach content behind the dialog. A dialog that
    // opens on top of another one marks the lower overlay inert and restores
    // it on close; the toast region stays reachable for live announcements.
    const overlay = panel.closest('.overlay');
    const inerted: HTMLElement[] = [];
    if (overlay) {
      for (const child of Array.from(document.body.children)) {
        if (child === overlay || !(child instanceof HTMLElement)) continue;
        if (child.classList.contains('toast-stack')) continue;
        if (!child.inert) {
          child.inert = true;
          inerted.push(child);
        }
      }
    }

    const previous = document.activeElement instanceof HTMLElement ? document.activeElement : null;

    const getFocusable = (): HTMLElement[] =>
      Array.from(panel.querySelectorAll<HTMLElement>(FOCUSABLE_SELECTOR)).filter(
        (element) =>
          !element.hasAttribute('disabled') &&
          element.getAttribute('aria-hidden') !== 'true' &&
          element.getClientRects().length > 0,
      );

    // Prefer an explicit target, then the first form field in the dialog body,
    // then the first focusable control, and finally the panel itself.
    const explicit = panel.querySelector<HTMLElement>('[data-autofocus]');
    const firstField = panel.querySelector<HTMLElement>(
      '.dialog-body input:not([disabled]):not([type="hidden"]), .dialog-body select:not([disabled]), .dialog-body textarea:not([disabled])',
    );
    const initial = explicit ?? firstField ?? getFocusable()[0] ?? panel;
    initial.focus({ preventScroll: true });

    const body = document.body;
    const previousOverflow = body.style.overflow;
    body.style.overflow = 'hidden';

    const handleKeyDown = (event: KeyboardEvent) => {
      if (!isTopDialog(dialogId)) return;
      if (event.key === 'Escape') {
        event.preventDefault();
        event.stopPropagation();
        onCloseRef.current();
        return;
      }
      if (event.key !== 'Tab') return;
      const items = getFocusable();
      if (items.length === 0) {
        event.preventDefault();
        panel.focus({ preventScroll: true });
        return;
      }
      const first = items[0];
      const last = items[items.length - 1];
      if (!first || !last) return;
      const active = document.activeElement;
      if (event.shiftKey) {
        if (active === first || !panel.contains(active)) {
          event.preventDefault();
          last.focus();
        }
      } else if (active === last || !panel.contains(active)) {
        event.preventDefault();
        first.focus();
      }
    };

    document.addEventListener('keydown', handleKeyDown, true);
    return () => {
      document.removeEventListener('keydown', handleKeyDown, true);
      const stackIndex = dialogStack.lastIndexOf(dialogId);
      if (stackIndex !== -1) dialogStack.splice(stackIndex, 1);
      for (const element of inerted) element.inert = false;
      body.style.overflow = previousOverflow;
      if (previous && document.contains(previous)) previous.focus({ preventScroll: true });
    };
  }, [open, dialogId]);

  return panelRef;
}

function Portal({ children }: { children: ReactNode }) {
  // Portals are only rendered from client interactions (dialogs and drawers start closed),
  // so document is always available here.
  if (typeof document === 'undefined') return null;
  return createPortal(children, document.body);
}

export interface DialogProps {
  open: boolean;
  onClose: () => void;
  title: string;
  description?: string;
  size?: 'sm' | 'md' | 'lg';
  children: ReactNode;
  footer?: ReactNode;
}

export function Dialog({ open, onClose, title, description, size = 'md', children, footer }: DialogProps) {
  const titleId = useId();
  const descId = useId();
  const panelRef = useDialogBehavior(open, onClose);
  if (!open) return null;
  return (
    <Portal>
      <div
        className="overlay"
        onMouseDown={(event) => {
          if (event.target === event.currentTarget) onClose();
        }}
      >
        <div
          ref={panelRef}
          className={`dialog dialog-${size}`}
          role="dialog"
          aria-modal="true"
          aria-labelledby={titleId}
          aria-describedby={description ? descId : undefined}
          tabIndex={-1}
        >
          <header className="dialog-head">
            <div className="dialog-head-text">
              <h2 id={titleId} className="dialog-title">
                {title}
              </h2>
              {description && (
                <p id={descId} className="dialog-desc">
                  {description}
                </p>
              )}
            </div>
            <button type="button" className="icon-btn" aria-label="Close dialog" onClick={onClose}>
              <IconX size={16} />
            </button>
          </header>
          <div className="dialog-body">{children}</div>
          {footer && <footer className="dialog-foot">{footer}</footer>}
        </div>
      </div>
    </Portal>
  );
}

/** Right-side drawer on desktop, full-screen sheet on mobile. */
export function SideSheet({
  open,
  onClose,
  labelledBy,
  children,
}: {
  open: boolean;
  onClose: () => void;
  labelledBy: string;
  children: ReactNode;
}) {
  const panelRef = useDialogBehavior(open, onClose);
  if (!open) return null;
  return (
    <Portal>
      <div
        className="overlay overlay-drawer"
        onMouseDown={(event) => {
          if (event.target === event.currentTarget) onClose();
        }}
      >
        <div
          ref={panelRef}
          className="drawer"
          role="dialog"
          aria-modal="true"
          aria-labelledby={labelledBy}
          tabIndex={-1}
        >
          {children}
        </div>
      </div>
    </Portal>
  );
}

// ---------------------------------------------------------------------------
// Confirm dialog
// ---------------------------------------------------------------------------

export interface ConfirmOptions {
  title: string;
  message: string;
  confirmLabel?: string;
  cancelLabel?: string;
  tone?: 'danger' | 'primary';
}

type ConfirmFn = (options: ConfirmOptions) => Promise<boolean>;

const ConfirmContext = createContext<ConfirmFn | null>(null);

export function useConfirm(): ConfirmFn {
  const value = useContext(ConfirmContext);
  if (!value) throw new Error('useConfirm must be used inside ConfirmProvider');
  return value;
}

interface PendingConfirm extends ConfirmOptions {
  resolve: (confirmed: boolean) => void;
}

export function ConfirmProvider({ children }: { children: ReactNode }) {
  const [request, setRequest] = useState<PendingConfirm | null>(null);
  const requestRef = useRef<PendingConfirm | null>(null);

  const confirm = useCallback<ConfirmFn>(
    (options) =>
      new Promise<boolean>((resolve) => {
        requestRef.current?.resolve(false);
        const next = { ...options, resolve };
        requestRef.current = next;
        setRequest(next);
      }),
    [],
  );

  const settle = useCallback((confirmed: boolean) => {
    const current = requestRef.current;
    if (!current) return;
    requestRef.current = null;
    current.resolve(confirmed);
    setRequest(null);
  }, []);

  const isDanger = request?.tone === 'danger';

  return (
    <ConfirmContext.Provider value={confirm}>
      {children}
      <Dialog
        open={request !== null}
        onClose={() => settle(false)}
        title={request?.title ?? ''}
        size="sm"
        footer={
          request ? (
            <>
              <Button onClick={() => settle(false)} data-autofocus>
                {request.cancelLabel ?? 'Cancel'}
              </Button>
              <Button
                variant={isDanger ? 'danger-solid' : 'primary'}
                onClick={() => settle(true)}
              >
                {request.confirmLabel ?? 'Confirm'}
              </Button>
            </>
          ) : undefined
        }
      >
        <p className="confirm-text">{request?.message}</p>
      </Dialog>
    </ConfirmContext.Provider>
  );
}

// ---------------------------------------------------------------------------
// Toasts
// ---------------------------------------------------------------------------

export type ToastTone = 'success' | 'error' | 'info';

export interface ToastApi {
  push: (tone: ToastTone, message: string) => void;
  success: (message: string) => void;
  error: (message: string) => void;
  info: (message: string) => void;
}

interface ToastItem {
  id: number;
  tone: ToastTone;
  message: string;
}

const ToastContext = createContext<ToastApi | null>(null);

export function useToast(): ToastApi {
  const value = useContext(ToastContext);
  if (!value) throw new Error('useToast must be used inside ToastProvider');
  return value;
}

/** Shows a toast for API failures, except 401 which returns to the login screen. */
export function useApiError(): (error: unknown) => void {
  const toast = useToast();
  return useCallback(
    (error: unknown) => {
      if (error instanceof ApiError && error.status === 401) return;
      toast.error(errorMessage(error));
    },
    [toast],
  );
}

function ToastCard({ toast, onDismiss }: { toast: ToastItem; onDismiss: (id: number) => void }) {
  return (
    <div className={`toast toast-${toast.tone}`}>
      <span className="toast-icon" aria-hidden="true">
        {toast.tone === 'success' ? (
          <IconCheck size={15} />
        ) : toast.tone === 'error' ? (
          <Marker shape="square" />
        ) : (
          <IconInfo size={15} />
        )}
      </span>
      <p className="toast-msg">{toast.message}</p>
      <button
        type="button"
        className="icon-btn icon-btn-sm"
        aria-label="Dismiss notification"
        onClick={() => onDismiss(toast.id)}
      >
        <IconX size={14} />
      </button>
    </div>
  );
}

export function ToastProvider({ children }: { children: ReactNode }) {
  const [toasts, setToasts] = useState<ToastItem[]>([]);
  const nextIdRef = useRef(1);
  const timersRef = useRef(new Map<number, number>());

  const dismiss = useCallback((id: number) => {
    setToasts((list) => list.filter((item) => item.id !== id));
    const timer = timersRef.current.get(id);
    if (timer !== undefined) {
      window.clearTimeout(timer);
      timersRef.current.delete(id);
    }
  }, []);

  const push = useCallback(
    (tone: ToastTone, message: string) => {
      const id = nextIdRef.current;
      nextIdRef.current += 1;
      setToasts((list) => [...list.slice(-3), { id, tone, message }]);
      const timer = window.setTimeout(
        () => {
          dismiss(id);
        },
        tone === 'error' ? 8000 : 5000,
      );
      timersRef.current.set(id, timer);
    },
    [dismiss],
  );

  useEffect(() => {
    const timers = timersRef.current;
    return () => {
      timers.forEach((timer) => window.clearTimeout(timer));
      timers.clear();
    };
  }, []);

  const api = useMemo<ToastApi>(
    () => ({
      push,
      success: (message) => push('success', message),
      error: (message) => push('error', message),
      info: (message) => push('info', message),
    }),
    [push],
  );

  const polite = toasts.filter((toast) => toast.tone !== 'error');
  const assertive = toasts.filter((toast) => toast.tone === 'error');

  return (
    <ToastContext.Provider value={api}>
      {children}
      <div className="toast-stack">
        <div className="toast-region" aria-live="polite" aria-atomic="false">
          {polite.map((toast) => (
            <ToastCard key={toast.id} toast={toast} onDismiss={dismiss} />
          ))}
        </div>
        <div className="toast-region" aria-live="assertive" aria-atomic="false">
          {assertive.map((toast) => (
            <ToastCard key={toast.id} toast={toast} onDismiss={dismiss} />
          ))}
        </div>
      </div>
    </ToastContext.Provider>
  );
}

// ---------------------------------------------------------------------------
// One-time secret reveal
// ---------------------------------------------------------------------------

export interface RevealField {
  label: string;
  value: string;
}

export function SecretRevealDialog({
  open,
  onClose,
  title,
  intro,
  fields,
  children,
}: {
  open: boolean;
  onClose: () => void;
  title: string;
  intro?: string;
  fields: RevealField[];
  children?: ReactNode;
}) {
  return (
    <Dialog
      open={open}
      onClose={onClose}
      title={title}
      description={intro}
      size="lg"
      footer={
        <Button variant="primary" onClick={onClose}>
          Done
        </Button>
      }
    >
      <div className="reveal-warning">
        <Marker shape="square" />
        <p>
          Shown once. Copy this value now. After you close this dialog it cannot be retrieved again.
        </p>
      </div>
      <dl className="reveal-list">
        {fields.map((field, index) => (
          <div key={field.label} className="reveal-row">
            <dt>{field.label}</dt>
            <dd>
              <code className="reveal-value">{field.value}</code>
              <CopyButton value={field.value} label={`Copy ${field.label.toLowerCase()}`} autoFocus={index === 0} />
            </dd>
          </div>
        ))}
      </dl>
      {children}
    </Dialog>
  );
}
