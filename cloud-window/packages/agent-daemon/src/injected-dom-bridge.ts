import type { FillCredentials } from '@cloud-window/shared';

/**
 * Injected via CDP `Page.addScriptToEvaluateOnNewDocument` + `Runtime.addBinding({ name: '__cwBridge' })`.
 * Uses CDP native binding instead of WebSocket so strict website CSP headers (GitHub/Stripe/Google) never block it.
 */
export const INJECTED_DOM_BRIDGE_SCRIPT = `
(() => {
  if (window.__cwInitialized) return;
  window.__cwInitialized = true;

  function emit(payload) {
    try {
      if (typeof window.__cwBridge === 'function') {
        window.__cwBridge(JSON.stringify(payload));
      }
    } catch (_) {}
  }

  function classifyInput(el) {
    if (!el || !el.tagName) return null;
    const tag = el.tagName.toLowerCase();
    const isEditable = el.isContentEditable;
    if (tag !== 'input' && tag !== 'textarea' && tag !== 'select' && !isEditable) {
      return null;
    }
    const rawType = (el.getAttribute && el.getAttribute('type') || 'text').toLowerCase();
    if (tag === 'input' && ['button', 'submit', 'checkbox', 'radio', 'hidden', 'file'].includes(rawType)) {
      return null;
    }
    const ac = (el.getAttribute && el.getAttribute('autocomplete') || '').toLowerCase();
    let inputType = 'text';
    if (ac === 'one-time-code') inputType = 'otp';
    else if (rawType === 'password') inputType = 'password';
    else if (rawType === 'email' || ac.includes('email')) inputType = 'email';
    else if (rawType === 'tel') inputType = 'tel';
    else if (rawType === 'url') inputType = 'url';
    else if (rawType === 'number') inputType = 'number';
    else if (rawType === 'search') inputType = 'search';

    const rect = el.getBoundingClientRect();
    return {
      tagName: tag,
      inputType,
      autocomplete: ac || undefined,
      placeholder: (el.getAttribute && el.getAttribute('placeholder')) || undefined,
      rect: {
        x: Math.round(rect.x),
        y: Math.round(rect.y),
        width: Math.round(rect.width),
        height: Math.round(rect.height),
      }
    };
  }

  window.__cwReadFocus = () => classifyInput(document.activeElement);

  document.addEventListener('focusin', (e) => {
    const meta = classifyInput(e.target);
    emit({ event: 'focus_change', focusedInput: meta });
  }, true);

  document.addEventListener('focusout', () => {
    setTimeout(() => {
      const meta = classifyInput(document.activeElement);
      emit({ event: 'focus_change', focusedInput: meta });
    }, 30);
  }, true);

  const notifyMeta = () => {
    emit({
      event: 'page_meta',
      url: location.href,
      title: document.title || location.hostname || 'Untitled',
    });
  };

  window.addEventListener('DOMContentLoaded', notifyMeta);
  window.addEventListener('load', notifyMeta);
  window.addEventListener('popstate', notifyMeta);
})();
`;

/**
 * Generates an isolated JS evaluation snippet to fill decrypted Face ID credentials into modern SPA forms
 * (compatible with React/Vue controlled inputs via native HTMLInputElement value descriptor).
 */
export function buildCredentialFillExpression(creds: FillCredentials): string {
  const payloadJson = JSON.stringify({
    username: creds.username,
    password: creds.password,
    otp: creds.otp ?? null,
    autoSubmit: creds.autoSubmit,
  });

  return `
(() => {
  const data = ${payloadJson};
  const filled = [];

  function isVisible(el) {
    if (!el) return false;
    const style = window.getComputedStyle(el);
    if (style.display === 'none' || style.visibility === 'hidden') return false;
    const r = el.getBoundingClientRect();
    return r.width > 0 && r.height > 0;
  }

  function setNativeValue(el, val) {
    el.focus();
    const proto = el.tagName === 'TEXTAREA'
      ? window.HTMLTextAreaElement.prototype
      : window.HTMLInputElement.prototype;
    const desc = Object.getOwnPropertyDescriptor(proto, 'value');
    if (desc && desc.set) {
      desc.set.call(el, val);
    } else {
      el.value = val;
    }
    el.dispatchEvent(new Event('input', { bubbles: true }));
    el.dispatchEvent(new Event('change', { bubbles: true }));
  }

  const inputs = Array.from(document.querySelectorAll('input')).filter(isVisible);
  const pwField = inputs.find((i) => (i.type || '').toLowerCase() === 'password');

  const userField = inputs.find((i) => {
    const t = (i.type || 'text').toLowerCase();
    if (!['text', 'email', 'tel'].includes(t)) return false;
    const ac = (i.autocomplete || '').toLowerCase();
    const nameId = ((i.name || '') + ' ' + (i.id || '') + ' ' + (i.placeholder || '')).toLowerCase();
    return (
      t === 'email' ||
      ac.includes('username') ||
      ac.includes('email') ||
      /user|login|email|account|phone/.test(nameId)
    );
  }) || inputs.find((i) => ['text', 'email'].includes((i.type || 'text').toLowerCase()) && i !== pwField);

  const otpField = inputs.find((i) => {
    const ac = (i.autocomplete || '').toLowerCase();
    const nameId = ((i.name || '') + ' ' + (i.id || '')).toLowerCase();
    return ac === 'one-time-code' || /otp|totp|2fa|code|token/.test(nameId);
  });

  if (userField && data.username) {
    setNativeValue(userField, data.username);
    filled.push('username');
  }
  if (pwField && data.password) {
    setNativeValue(pwField, data.password);
    filled.push('password');
  }
  if (otpField && data.otp) {
    setNativeValue(otpField, data.otp);
    filled.push('otp');
  }

  if (data.autoSubmit) {
    const form = (pwField && pwField.form) || (userField && userField.form) || document.querySelector('form');
    const submitBtn = (form && form.querySelector('button[type="submit"], input[type="submit"], button:not([type="button"])'))
      || document.querySelector('button[type="submit"], input[type="submit"]');
    if (submitBtn) {
      submitBtn.click();
      filled.push('submitted');
    } else if (form) {
      form.requestSubmit ? form.requestSubmit() : form.submit();
      filled.push('submitted');
    }
  }

  return { ok: filled.length > 0, filledFields: filled };
})()
`;
}

/**
 * Generates an interactive DOM accessibility snapshot for AI Agents (MCP `browser_snapshot` tool).
 */
export const AGENT_DOM_SNAPSHOT_EXPRESSION = `
(() => {
  const interactive = Array.from(
    document.querySelectorAll('a[href], button, input, textarea, select, [role="button"]')
  );
  const elements = [];
  let refId = 1;
  for (const el of interactive) {
    const r = el.getBoundingClientRect();
    if (r.width <= 0 || r.height <= 0) continue;
    const tag = el.tagName.toLowerCase();
    const type = el.getAttribute('type') || undefined;
    const label = (
      el.innerText ||
      el.getAttribute('aria-label') ||
      el.getAttribute('placeholder') ||
      el.getAttribute('name') ||
      el.value ||
      ''
    ).trim().slice(0, 80);
    el.setAttribute('data-cw-ref', String(refId));
    elements.push({
      ref: refId,
      tag,
      type,
      label,
      x: Math.round(r.x + r.width / 2),
      y: Math.round(r.y + r.height / 2),
    });
    refId++;
    if (elements.length >= 60) break;
  }
  const hasPasswordInput = Boolean(document.querySelector('input[type="password"]'));
  const bodyText = (document.body ? document.body.innerText : '').trim().slice(0, 1500);
  return {
    url: location.href,
    title: document.title,
    hasPasswordInput,
    bodyExcerpt: bodyText,
    interactiveElements: elements,
  };
})()
`;
