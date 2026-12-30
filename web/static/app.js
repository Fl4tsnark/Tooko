import { applyStaticI18n, localizeError, t, toggleLang } from './i18n.js?v=47';
import { renderQRSvg } from './qr.js?v=47';

const $ = (id) => document.getElementById(id);

const DRAFT_KEY = 'tooko-draft';
const THEME_KEY = 'tooko-theme';
const PINNED_COLLAPSED_KEY = 'tooko-pinned-collapsed';
const themeMedia = window.matchMedia('(prefers-color-scheme: dark)');
const WAKEUP_THROTTLE_MS = 1500;
const WS_PING_TIMEOUT_MS = 3000;
const FALLBACK_POLL_MS = 5000;
const MAX_BATCH_FILES = 32;

let authChannel = null;
try {
  authChannel = typeof BroadcastChannel === 'function' ? new BroadcastChannel('tooko-auth') : null;
} catch {
  authChannel = null;
}

const state = {
  authenticated: false,
  authRequired: true,
  multiSpace: false,
  spaceId: '',
  isAdmin: false,
  canInvite: false,
  authGeneration: 0,
  listGeneration: 0,
  revalidatePromise: null,
  config: { maxUploadMB: 256, maxBatchMB: 1024, maxBatchUnlimited: false, fileRetentionDays: 7, maxStorageMB: 0, permanentSession: true },
  maxBatchUnlimited: false,
  themeMode: 'system',
  items: [],
  itemNodes: new Map(),
  seenCreatedIds: new Set(),
  hasMore: false,
  pinnedCount: 0,
  pinnedCollapsed: false,
  pinnedAutoLoadCount: 0,
  pinnedAutoLoadInFlight: false,
  hasLoadedOnce: false,
  stats: null,
  filterType: 'all',
  searchQuery: '',
  searchTimer: null,
  pendingFiles: [],
  activeUploadXHR: null,
  uploadingQueue: false,
  sendingText: false,
  uploadQueueAborted: false,
  pendingSendKey: '',
  pendingSendIntent: '',
  ws: null,
  wsConnected: false,
  wsStatus: 'connecting',
  wsReconnectDelay: 1000,
  wsTimer: null,
  wsPingTimer: null,
  fallbackPollTimer: null,
  lastWakeupSyncAt: 0,
  wakeupTrailingTimer: null,
  syncInFlight: false,
  syncPendingAgain: false,
  loadingMore: false,
  mutationVersion: 0,
  editingId: null,
  activeEditCancel: null,
  lightboxImages: [],
  lightboxIndex: -1,
  lightboxZoomed: false,
  deleteConfirmId: null,
  deleteConfirmTimer: null,
  clearDoneConfirm: false,
  clearDoneTimer: null,
  noticeTimer: null,
  dragDepth: 0,
  storageOpen: false,
  storageSummary: null,
  adminStorage: null,
  storageLoadSeq: 0,
  storageApplyExisting: false,
  storageDeleteConfirmId: null,
  storageDeleteConfirmTimer: null,
  storagePurgeConfirm: false,
  storagePurgeTimer: null,
  storageInviteOpen: false,
  storageInvites: [],
  storageInviteLoaded: false,
  storageInviteDraft: { suggestedSpaceId: '', fileRetentionDays: 7, ttlHours: 24 },
  storageLastInviteUrl: '',
  storageInviteFeedback: '',
  storageInviteFeedbackTimer: null,
  storageInviteSeq: 0,
  storageSuspendConfirmSpace: null,
  storageSuspendConfirmTimer: null,
  storageSpacesOpen: false,
  press: null,
  drag: null,
  suppressClickUntil: 0,
  deferredReorderSync: false,
};

const ICONS = {
  copy: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.75" stroke-linecap="round" stroke-linejoin="round"><rect x="9" y="9" width="13" height="13" rx="2"/><path d="M5 15H4a2 2 0 0 1-2-2V4a2 2 0 0 1 2-2h9a2 2 0 0 1 2 2v1"/></svg>',
  check: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><polyline points="20 6 9 17 4 12"/></svg>',
  download: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.75" stroke-linecap="round" stroke-linejoin="round"><path d="M21 15v4a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2v-4"/><polyline points="7 10 12 15 17 10"/><line x1="12" y1="15" x2="12" y2="3"/></svg>',
  edit: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.75" stroke-linecap="round" stroke-linejoin="round"><path d="M12 20h9"/><path d="M16.5 3.5a2.12 2.12 0 1 1 3 3L7 19l-4 1 1-4Z"/></svg>',
  toTodo: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.75" stroke-linecap="round" stroke-linejoin="round"><rect x="3" y="3" width="18" height="18" rx="4"/><path d="m9 12 2 2 4-4"/></svg>',
  removeTodo: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.75" stroke-linecap="round" stroke-linejoin="round"><rect x="3" y="3" width="18" height="18" rx="4"/><path d="M8 12h8"/></svg>',
  pinOutline: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.75" stroke-linecap="round" stroke-linejoin="round"><path d="M12 17v5"/><path d="M9 10.76a2 2 0 0 1-1.11 1.79l-1.78.9A2 2 0 0 0 5 15.24V16h14v-.76a2 2 0 0 0-1.11-1.79l-1.78-.9A2 2 0 0 1 15 10.76V7a1 1 0 0 1 1-1 2 2 0 0 0 0-4H8a2 2 0 0 0 0 4 1 1 0 0 1 1 1Z"/></svg>',
  pinFilled: '<svg viewBox="0 0 24 24" fill="currentColor" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round"><path d="M12 17v5"/><path d="M9 10.76a2 2 0 0 1-1.11 1.79l-1.78.9A2 2 0 0 0 5 15.24V16h14v-.76a2 2 0 0 0-1.11-1.79l-1.78-.9A2 2 0 0 1 15 10.76V7a1 1 0 0 1 1-1 2 2 0 0 0 0-4H8a2 2 0 0 0 0 4 1 1 0 0 1 1 1Z"/></svg>',
  share: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.75" stroke-linecap="round" stroke-linejoin="round"><path d="M10 13a5 5 0 0 0 7.54.54l3-3a5 5 0 0 0-7.07-7.07l-1.72 1.71"/><path d="M14 11a5 5 0 0 0-7.54-.54l-3 3a5 5 0 0 0 7.07 7.07l1.71-1.71"/></svg>',
  trash: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.75" stroke-linecap="round" stroke-linejoin="round"><path d="M3 6h18"/><path d="M19 6v14a2 2 0 0 1-2 2H7a2 2 0 0 1-2-2V6"/><path d="M8 6V4a2 2 0 0 1 2-2h4a2 2 0 0 1 2 2v2"/></svg>',
};

const isTouchDevice = () =>
  window.matchMedia('(hover: none) and (pointer: coarse)').matches;

function compareItems(a, b) {
  if (Boolean(a.completed) !== Boolean(b.completed)) return a.completed ? 1 : -1;
  if (Boolean(a.pinned) !== Boolean(b.pinned)) return a.pinned ? -1 : 1;
  const sa = Number(a.sortOrder || a.id || 0);
  const sb = Number(b.sortOrder || b.id || 0);
  if (sa !== sb) return sb - sa;
  return b.id - a.id;
}

function itemSignature(item) {
  const atts = Array.isArray(item.attachments) ? item.attachments : [];
  const attSignature = `${atts.length}|${atts.map((att) => att.id || 0).join(',')}`;
  return `${item.type}|${item.isTodo ? 1 : 0}|${item.completed ? 1 : 0}|${item.pinned ? 1 : 0}|${item.updatedAt || 0}|${item.content || ''}|${item.fileName || ''}|${item.expiresAt || 0}|${attSignature}`;
}

/* ---------- Theme ---------- */
function initTheme() {
  let saved = null;
  try {
    saved = localStorage.getItem(THEME_KEY);
  } catch {}
  const mode = saved === 'light' || saved === 'dark' || saved === 'system' ? saved : 'system';
  applyTheme(mode);
  const handleSystemThemeChange = () => {
    if (state.themeMode === 'system') applyTheme('system');
  };
  if (typeof themeMedia.addEventListener === 'function') {
    themeMedia.addEventListener('change', handleSystemThemeChange);
  } else if (typeof themeMedia.addListener === 'function') {
    themeMedia.addListener(handleSystemThemeChange);
  }
}

function applyTheme(mode) {
  state.themeMode = mode === 'light' || mode === 'dark' ? mode : 'system';
  const resolved =
    state.themeMode === 'system' ? (themeMedia.matches ? 'dark' : 'light') : state.themeMode;
  const isDark = resolved === 'dark';
  document.documentElement.setAttribute('data-theme', resolved);
  document.documentElement.style.colorScheme = isDark ? 'dark' : 'only light';
  $('theme-icon-system').classList.toggle('hidden', state.themeMode !== 'system');
  $('theme-icon-sun').classList.toggle('hidden', state.themeMode !== 'light');
  $('theme-icon-moon').classList.toggle('hidden', state.themeMode !== 'dark');
  const metaScheme = document.querySelector('meta[name="color-scheme"]');
  if (metaScheme) {
    metaScheme.setAttribute('content', isDark ? 'dark' : 'only light');
  }
  const metaTheme = document.querySelector('meta[name="theme-color"]');
  if (metaTheme) {
    metaTheme.setAttribute('content', isDark ? '#121212' : '#f3f3f1');
  }
  syncThemeButtonLabel();
}

function syncThemeButtonLabel() {
  const btn = $('theme-toggle');
  if (!btn) return;
  const labelKey =
    state.themeMode === 'light'
      ? 'themeLight'
      : state.themeMode === 'dark'
        ? 'themeDark'
        : 'themeSystem';
  const label = t(labelKey);
  btn.setAttribute('title', label);
  btn.setAttribute('aria-label', label);
}

function toggleTheme() {
  const next =
    state.themeMode === 'system' ? 'light' : state.themeMode === 'light' ? 'dark' : 'system';
  try {
    localStorage.setItem(THEME_KEY, next);
  } catch {}
  applyTheme(next);
}

/* ---------- Draft Persistence ---------- */
function draftStorageKey() {
  if (state.multiSpace && state.spaceId && state.spaceId !== 'default') {
    return `${DRAFT_KEY}:${state.spaceId}`;
  }
  return DRAFT_KEY;
}

function restoreDraft() {
  try {
    const saved = localStorage.getItem(draftStorageKey()) || '';
    $('msg-input').value = saved;
    autoResizeInput();
  } catch {}
}

function saveDraft(text) {
  try {
    const key = draftStorageKey();
    if (text) localStorage.setItem(key, text);
    else localStorage.removeItem(key);
  } catch {}
}

/* ---------- Pinned Group Persistence & Helpers ---------- */
function pinnedCollapsedStorageKey() {
  if (state.multiSpace && state.spaceId) {
    return `${PINNED_COLLAPSED_KEY}:${state.spaceId}`;
  }
  return PINNED_COLLAPSED_KEY;
}

function loadPinnedCollapsed() {
  try {
    const current = localStorage.getItem(pinnedCollapsedStorageKey());
    if (current === '1') return true;
    if (current === '0') return false;
    if (state.multiSpace && state.spaceId === 'default') {
      const legacy = localStorage.getItem(PINNED_COLLAPSED_KEY);
      if (legacy === '1') return true;
      if (legacy === '0') return false;
    }
    return false;
  } catch {
    return false;
  }
}

function savePinnedCollapsed() {
  try {
    localStorage.setItem(
      pinnedCollapsedStorageKey(),
      state.pinnedCollapsed ? '1' : '0'
    );
  } catch {}
}

function itemClassNames(item, ...classes) {
  const parts = classes.filter(Boolean);
  if (item.isTodo && item.completed) parts.push('todo-done');
  if (item.pinned && !item.completed) parts.push('is-pinned-active');
  return parts.join(' ');
}

function activePinnedItems() {
  return state.items.filter((item) => item.pinned && !item.completed);
}

function syncPinnedHeader() {
  const header = $('pinned-header');
  const list = $('item-list');
  if (!header || !list) return;

  const activePinned = activePinnedItems();
  const pinnedCount = Math.max(activePinned.length, Number(state.pinnedCount) || 0);
  if (!pinnedCount || !state.authenticated) {
    header.classList.add('hidden');
    header.innerHTML = '';
    list.classList.remove('pinned-collapsed');
    syncListSubbar();
    return;
  }

  const collapsed = Boolean(state.pinnedCollapsed);
  list.classList.toggle('pinned-collapsed', collapsed);
  header.classList.remove('hidden');
  header.setAttribute('aria-expanded', String(!collapsed));
  header.title = t(collapsed ? 'expandPinned' : 'collapsePinned');
  header.innerHTML = '';

  const lead = document.createElement('span');
  lead.className = 'pinned-header-lead';
  lead.textContent = `${collapsed ? '▸' : '▾'} ${t('pinnedGroup', { n: pinnedCount })}`;
  header.appendChild(lead);

  if (
    collapsed &&
    state.hasMore &&
    !state.pinnedAutoLoadInFlight &&
    state.pinnedAutoLoadCount < 3 &&
    !state.drag
  ) {
    const hasNonPinnedLoaded = state.items.some((item) => !(item.pinned && !item.completed));
    const lastItem = state.items[state.items.length - 1];
    if (!hasNonPinnedLoaded && lastItem && lastItem.id > 0) {
      state.pinnedAutoLoadCount += 1;
      state.pinnedAutoLoadInFlight = true;
      loadItems({ reset: false, before: lastItem.id }).finally(() => {
        state.pinnedAutoLoadInFlight = false;
        syncPinnedHeader();
      });
    }
  }
  syncListSubbar();
}

function getAttachments(item) {
  if (!item) return [];
  if (Array.isArray(item.attachments) && item.attachments.length > 0) {
    return item.attachments;
  }
  if (item.type === 'text') return [];
  return [{
    id: 0,
    type: item.type === 'image' ? 'image' : 'file',
    fileName: item.fileName || '',
    fileSize: item.fileSize || 0,
    mimeType: item.mimeType || '',
    width: item.width || 0,
    height: item.height || 0,
    sortOrder: 0,
  }];
}

function itemHasStoredAttachments(item) {
  return Boolean(
    item &&
      ((Number(item.fileSize) || 0) > 0 ||
        (Array.isArray(item.attachments) && item.attachments.length > 0))
  );
}

function isRasterImageMime(mimeType) {
  const base = String(mimeType || '').toLowerCase().split(';')[0].trim();
  return [
    'image/png',
    'image/jpeg',
    'image/gif',
    'image/webp',
    'image/bmp',
    'image/avif',
  ].includes(base);
}

function isAttachmentImage(att) {
  if (!att) return false;
  if (att.type) return att.type === 'image';
  return isRasterImageMime(att.mimeType);
}

function attachmentUrl(itemId, att, download = false) {
  const params = new URLSearchParams();
  if (download) params.set('download', '1');
  if (state.multiSpace && state.spaceId) params.set('s', state.spaceId);
  const query = params.toString();
  const attId = att && Number(att.id) > 0 ? Number(att.id) : 0;
  const base = attId > 0 ? `/api/files/${itemId}/${attId}` : `/api/files/${itemId}`;
  return query ? `${base}?${query}` : base;
}

function fileUrl(id, download = false) {
  return attachmentUrl(id, null, download);
}

function maxUploadBytes() {
  return Math.max(0, Number(state.config.maxUploadMB) || 0) * 1024 * 1024;
}

function effectiveMaxBatchMB() {
  if (state.maxBatchUnlimited) return 0;
  const batchMB = Math.max(0, Number(state.config.maxBatchMB) || 0);
  if (batchMB > 0) return batchMB;
  const uploadMB = Math.max(0, Number(state.config.maxUploadMB) || 0);
  return uploadMB > 0 ? uploadMB * 4 : 0;
}

function maxBatchBytes() {
  return effectiveMaxBatchMB() * 1024 * 1024;
}

/* ---------- Error-Only Notice ---------- */
function showNotice(text, duration = 2600) {
  const el = $('notice');
  el.textContent = text;
  el.classList.remove('hidden');
  clearTimeout(state.noticeTimer);
  state.noticeTimer = setTimeout(() => el.classList.add('hidden'), duration);
}

function updateStorageTitle() {
  const days = Number(state.config.fileRetentionDays) || 0;
  const rule = days > 0 ? t('storageRuleFiles', { days }) : t('storageRuleAll');
  const btn = $('storage-text');
  if (btn) btn.title = t('storageTitle', { rule, max: state.config.maxUploadMB });
}

function syncSpaceBadge() {
  const badge = $('space-badge');
  if (!badge) return;
  const show = Boolean(state.authenticated && state.multiSpace && state.spaceId);
  if (show) {
    badge.textContent = `· ${state.spaceId}`;
    badge.title = t('spaceBadgeTitle', { space: state.spaceId });
    badge.classList.remove('hidden');
  } else {
    badge.classList.add('hidden');
    badge.textContent = '';
    badge.removeAttribute('title');
  }
}

function updateDynamicI18n() {
  applyStaticI18n();
  syncThemeButtonLabel();
  updateStorageTitle();
  syncSpaceBadge();
  $('ws-dot').title =
    state.wsStatus === 'connected'
      ? t('wsLive')
      : state.wsStatus === 'offline'
        ? t('wsReconnecting')
        : t('wsConnecting');
  syncComposerMode();
  syncTodoClearBar();
  syncListVisibility();
  if (!$('lightbox').classList.contains('hidden')) renderLightbox();
  if (state.authenticated) renderAllItems();
  syncPinnedHeader();
  if (state.storageOpen) renderStoragePopover();
}

/* ---------- Formatting ---------- */
function formatBytes(bytes) {
  if (!bytes || bytes <= 0) return '0 B';
  const units = ['B', 'KB', 'MB', 'GB'];
  let idx = 0;
  let val = bytes;
  while (val >= 1024 && idx < units.length - 1) {
    val /= 1024;
    idx++;
  }
  return `${val < 10 && idx > 0 ? val.toFixed(1) : Math.round(val)} ${units[idx]}`;
}

function formatTime(ms) {
  const now = Date.now();
  const diff = now - ms;
  if (diff > -5 * 60 * 1000 && diff < 60 * 1000) return t('justNow');
  if (diff >= 0 && diff < 60 * 60 * 1000) return t('minutesAgo', { n: Math.floor(diff / 60000) });

  const d = new Date(ms);
  const cur = new Date(now);
  const hm = `${String(d.getHours()).padStart(2, '0')}:${String(d.getMinutes()).padStart(2, '0')}`;
  const today = new Date(cur.getFullYear(), cur.getMonth(), cur.getDate());
  const target = new Date(d.getFullYear(), d.getMonth(), d.getDate());
  const days = Math.round((today - target) / 86400000);
  if (days === 0) return hm;
  if (days === 1) return t('yesterday', { time: hm });
  if (d.getFullYear() === cur.getFullYear()) return `${d.getMonth() + 1}/${d.getDate()} ${hm}`;
  return `${d.getFullYear()}/${d.getMonth() + 1}/${d.getDate()}`;
}

function formatFullDateTime(ms) {
  const d = new Date(ms);
  const pad = (n) => String(n).padStart(2, '0');
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())} ${pad(d.getHours())}:${pad(d.getMinutes())}:${pad(d.getSeconds())}`;
}

function formatRemaining(expiresAt) {
  if (!expiresAt) return '';
  const diff = expiresAt - Date.now();
  if (diff <= 0) return t('expiringSoon');
  const hours = Math.ceil(diff / 3600000);
  if (hours < 24) return t('expiresInHours', { n: hours });
  const adjDiff = Math.max(1, diff - 5 * 60 * 1000);
  const days = Math.ceil(adjDiff / 86400000);
  return t('expiresInDays', { n: days });
}

function countChars(text) {
  return Array.from(text || '').length;
}

function refreshRelativeTimes() {
  if (!state.authenticated || document.visibilityState !== 'visible') return;
  document.querySelectorAll('[data-ts]').forEach((el) => {
    const ts = Number(el.dataset.ts);
    if (ts > 0) {
      const next = formatTime(ts);
      if (el.textContent !== next) el.textContent = next;
    }
  });
  document.querySelectorAll('[data-exp]').forEach((el) => {
    const exp = Number(el.dataset.exp);
    if (exp > 0) {
      const next = formatRemaining(exp);
      if (el.textContent !== next) el.textContent = next;
    }
  });
}

function isTextReadableFile(item, att = null) {
  if (!item) return false;
  const fileSize = att ? (att.fileSize || 0) : (item.fileSize || 0);
  if (fileSize > 512 * 1024) return false;
  const mt = ((att && att.mimeType) || item.mimeType || '').toLowerCase();
  if (mt.startsWith('text/') || mt === 'application/json' || mt === 'application/xml' || mt === 'application/javascript') {
    return true;
  }
  const fileName = (att && att.fileName) || item.fileName || '';
  const ext = (fileName.split('.').pop() || '').toLowerCase();
  return [
    'txt', 'md', 'json', 'yaml', 'yml', 'toml', 'ini', 'conf', 'cfg', 'env', 'log', 'csv',
    'sh', 'bash', 'ps1', 'bat', 'cmd', 'py', 'go', 'js', 'ts', 'jsx', 'tsx', 'rs', 'java',
    'c', 'cpp', 'h', 'hpp', 'css', 'html', 'htm', 'xml', 'sql', 'dockerfile', 'caddyfile',
  ].includes(ext);
}

function fileExtLabel(filename) {
  if (!filename || !filename.includes('.')) return 'FILE';
  const ext = filename.split('.').pop().toUpperCase();
  return ext.length > 4 ? ext.slice(0, 4) : ext || 'FILE';
}

function looksLikeCodeBlock(text) {
  const t = text.trim();
  if (t.startsWith('```') && t.endsWith('```')) return true;
  if ((t.startsWith('{') && t.endsWith('}')) || (t.startsWith('[') && t.endsWith(']'))) {
    if (t.includes('\n')) {
      try { JSON.parse(t); return true; } catch {}
    }
  }
  return false;
}

function linkifyToFragment(text) {
  const frag = document.createDocumentFragment();
  const urlRe = /(https?:\/\/[^\s<>"'`]+)/g;
  let lastIndex = 0;
  let match;
  while ((match = urlRe.exec(text)) !== null) {
    if (match.index > lastIndex) {
      frag.appendChild(document.createTextNode(text.slice(lastIndex, match.index)));
    }
    let url = match[0];
    let trailing = '';
    while (/[.,!?;:)\]}，。！？；：）】》]$/.test(url)) {
      trailing = url.slice(-1) + trailing;
      url = url.slice(0, -1);
    }
    const a = document.createElement('a');
    a.href = url;
    a.target = '_blank';
    a.rel = 'noopener noreferrer';
    a.textContent = url;
    frag.appendChild(a);
    if (trailing) frag.appendChild(document.createTextNode(trailing));
    lastIndex = match.index + match[0].length;
  }
  if (lastIndex < text.length) {
    frag.appendChild(document.createTextNode(text.slice(lastIndex)));
  }
  return frag;
}

function buildMetaLine(item, primaryStats = []) {
  const frag = document.createDocumentFragment();
  const appendSep = (parent = frag) => {
    if (parent.childNodes.length > 0 || (parent !== frag && frag.childNodes.length > 0)) {
      parent.appendChild(document.createTextNode(' · '));
    }
  };

  // Priority 1: Type + Completed
  if (item.isTodo) {
    const todoLabel = document.createElement('span');
    todoLabel.className = 'type-label kind-todo';
    todoLabel.textContent = t('typeTodo');
    frag.appendChild(todoLabel);
  } else {
    const kindLabel = document.createElement('span');
    kindLabel.className = `type-label kind-${item.type}`;
    kindLabel.textContent = t(
      item.type === 'text' ? 'typeText' :
      item.type === 'image' ? 'typeImage' : 'typeFile'
    );
    frag.appendChild(kindLabel);
  }

  if (item.isTodo && item.completed) {
    appendSep();
    frag.appendChild(document.createTextNode(t('done')));
  }

  // Priority 2: Relative send time (always visible on mobile & desktop)
  appendSep();
  const timeEl = document.createElement('span');
  timeEl.dataset.ts = String(item.createdAt);
  timeEl.textContent = formatTime(item.createdAt);
  timeEl.title = t('sentAt', { time: formatFullDateTime(item.createdAt) });
  frag.appendChild(timeEl);

  // Priority 3: Size / Char count
  const sizeEl = document.createElement('span');
  sizeEl.className = 'meta-size';
  for (const p of primaryStats) {
    if (!p) continue;
    sizeEl.appendChild(document.createTextNode(` · ${p}`));
  }
  if (sizeEl.childNodes.length > 0) frag.appendChild(sizeEl);

  // Priority 4 (secondary): Device & Expiry — visible inline on desktop, tucked into tap-detail on mobile
  const secondary = document.createElement('span');
  secondary.className = 'meta-secondary';

  if (item.device) {
    appendSep(secondary);
    secondary.appendChild(document.createTextNode(item.device));
  }

  if (!item.pinned && !(item.isTodo && !item.completed) && item.expiresAt) {
    const rem = formatRemaining(item.expiresAt);
    if (rem) {
      appendSep(secondary);
      const expEl = document.createElement('span');
      expEl.dataset.exp = String(item.expiresAt);
      expEl.textContent = rem;
      expEl.title = t('expiresAtTitle', { time: formatFullDateTime(item.expiresAt) });
      secondary.appendChild(expEl);
    }
  }

  if (secondary.childNodes.length > 0) {
    frag.appendChild(secondary);
  }
  return frag;
}

function attachDetailToggle(row, metaEl, item) {
  metaEl.title = t('expandDetails');
  metaEl.setAttribute('role', 'button');
  metaEl.setAttribute('aria-expanded', 'false');

  let detailEl = null;
  metaEl.addEventListener('click', () => {
    if (detailEl) {
      const hidden = detailEl.classList.toggle('hidden');
      metaEl.classList.toggle('expanded', !hidden);
      metaEl.setAttribute('aria-expanded', String(!hidden));
      return;
    }
    detailEl = buildDetailPanel(item);
    row.appendChild(detailEl);
    metaEl.classList.add('expanded');
    metaEl.setAttribute('aria-expanded', 'true');
  });
}

function buildDetailPanel(item) {
  const panel = document.createElement('div');
  panel.className = 'row-detail';

  const grid = document.createElement('div');
  grid.className = 'detail-meta-grid';

  const add = (key, val) => {
    if (!val) return;
    const box = document.createElement('span');
    box.className = 'detail-item';
    const k = document.createElement('span');
    k.className = 'detail-key';
    k.textContent = key;
    const v = document.createElement('span');
    v.className = 'detail-val';
    v.textContent = val;
    box.appendChild(k);
    box.appendChild(v);
    grid.appendChild(box);
  };

  add(t('detailSent'), formatFullDateTime(item.createdAt));
  if (item.updatedAt && item.updatedAt > item.createdAt) {
    add(t('detailUpdated'), formatFullDateTime(item.updatedAt));
  }
  if (item.device) add(t('detailDevice'), item.device);
  if (item.isTodo) {
    add(t('detailTodo'), item.completed ? t('detailCompleted') : t('detailOpen'));
  }

  if (item.type === 'text') {
    add(t('detailLength'), t('chars', { n: countChars(item.content) }));
    add(t('detailRetention'), t('permanent'));
  } else {
    const atts = getAttachments(item);
    if (atts.length > 1) {
      add(
        t(item.type === 'image' ? 'typeImage' : 'typeFile'),
        t(item.type === 'image' ? 'imageCount' : 'fileCount', { n: atts.length })
      );
    }
    add(t('detailSize'), formatBytes(item.fileSize));
    if (item.type === 'image' && item.width > 0 && item.height > 0) {
      add(t('detailDimensions'), `${item.width} × ${item.height}`);
    }
    if (item.pinned) {
      add(t('detailRetention'), t('pinnedKept'));
    } else if (item.isTodo && !item.completed) {
      add(t('detailRetention'), t('todoKept'));
    } else if (item.expiresAt) {
      add(
        t('detailExpires'),
        t('expiryValue', {
          remaining: formatRemaining(item.expiresAt),
          time: formatFullDateTime(item.expiresAt).slice(0, 16),
        })
      );
    } else {
      add(t('detailRetention'), t('permanent'));
    }
    if (item.fileName) add(t('detailName'), item.fileName);
    if (item.content) add(t('detailNote'), item.content);
  }

  panel.appendChild(grid);

  const controls = document.createElement('div');
  controls.className = 'detail-controls';
  const expiryControls = buildDetailExpiryControls(item);
  if (expiryControls) controls.appendChild(expiryControls);
  const share = buildDetailShareControls(item);
  controls.appendChild(share.block);

  const bar = document.createElement('div');
  bar.className = 'detail-bar';
  const nextTodo = !item.isTodo;
  const todoBtn = document.createElement('button');
  todoBtn.type = 'button';
  todoBtn.className = nextTodo ? 'detail-action is-add' : 'detail-action is-remove';
  todoBtn.innerHTML = `${nextTodo ? ICONS.toTodo : ICONS.removeTodo}<span>${t(nextTodo ? 'convertToTodo' : 'removeFromTodo')}</span>`;
  todoBtn.addEventListener('click', () => handleSetTodo(item.id, nextTodo, todoBtn));
  bar.appendChild(todoBtn);
  controls.appendChild(bar);
  controls.appendChild(share.qrPanel);

  panel.appendChild(controls);
  return panel;
}

function buildDetailExpiryControls(item) {
  if (!item || (item.type !== 'image' && item.type !== 'file')) return null;
  const effectiveDays = Number(state.config.fileRetentionDays) || 0;
  const now = Date.now();
  const dayMs = 86400000;
  let actions = [];

  if (!item.expiresAt) {
    if (effectiveDays > 0) {
      actions = [{ key: 'resetExpiry', payload: { reset: true }, danger: true }];
    } else {
      actions = [{ key: 'reset7d', payload: { setDays: 7 }, danger: true }];
    }
  } else {
    actions.push(
      { key: 'storageExtend7', payload: { extendDays: 7 } },
      { key: 'storageExtend30', payload: { extendDays: 30 } },
      { key: 'storageKeepPermanent', payload: { permanent: true } }
    );
    if (effectiveDays > 0 && item.expiresAt > now + (effectiveDays + 1) * dayMs) {
      actions.push({ key: 'resetExpiry', payload: { reset: true } });
    }
  }

  if (actions.length === 0) return null;

  const block = document.createElement('div');
  block.className = 'detail-expiry';
  const label = document.createElement('span');
  label.className = 'detail-share-label';
  label.textContent = t('detailRetention');
  block.appendChild(label);

  const group = document.createElement('span');
  group.className = 'detail-expiry-actions';

  let armedBtn = null;
  let armedTimer = null;
  const disarm = (restore = true) => {
    if (armedTimer) {
      clearTimeout(armedTimer);
      armedTimer = null;
    }
    if (armedBtn) {
      if (restore) armedBtn.textContent = armedBtn.dataset.label || '';
      armedBtn.classList.remove('confirm-expiry', 'confirm-danger');
      armedBtn.style.minWidth = '';
      armedBtn = null;
    }
  };

  for (const action of actions) {
    const btn = document.createElement('button');
    btn.type = 'button';
    btn.className = 'share-action';
    const actionLabel = t(action.key);
    btn.textContent = actionLabel;
    btn.dataset.label = actionLabel;
    btn.addEventListener('click', () => {
      if (btn.disabled) return;
      if (armedBtn !== btn) {
        disarm();
        armedBtn = btn;
        const w = Math.ceil(btn.getBoundingClientRect().width);
        btn.style.minWidth = `${w}px`;
        btn.textContent = t('confirm');
        btn.classList.add('confirm-expiry');
        if (action.danger) btn.classList.add('confirm-danger');
        armedTimer = setTimeout(() => disarm(), 3000);
        return;
      }
      disarm(false);
      handleExpiryAction(item, action.payload, btn);
    });
    group.appendChild(btn);
  }
  block.appendChild(group);
  return block;
}

async function handleExpiryAction(item, payload, btn) {
  btn.disabled = true;
  const oldNode = btn.closest('.item-row');
  try {
    const updated = await apiFetch(`/api/messages/${item.id}/expiry`, {
      method: 'PATCH',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(payload),
    });
    updateItemIncrementally(updated);
    if (btn.isConnected) {
      btn.disabled = false;
      btn.textContent = btn.dataset.label || btn.textContent;
      btn.classList.remove('confirm-expiry', 'confirm-danger');
      btn.style.minWidth = '';
    }
    const newNode = state.itemNodes.get(item.id);
    if (newNode && newNode !== oldNode) {
      const meta = newNode.querySelector('.row-meta');
      if (meta) meta.click();
    }
  } catch (err) {
    showNotice(localizeError(err.message));
    if (btn.isConnected) {
      btn.disabled = false;
      btn.textContent = btn.dataset.label || btn.textContent;
      btn.classList.remove('confirm-expiry', 'confirm-danger');
      btn.style.minWidth = '';
    }
  }
}

function buildDetailShareControls(item) {
  const block = document.createElement('div');
  block.className = 'detail-share';

  const label = document.createElement('span');
  label.className = 'detail-share-label';
  label.textContent = t('shareLabel');
  const shareLeft = document.createElement('span');
  shareLeft.className = 'detail-share-left';
  shareLeft.appendChild(label);

  let selectedTtl = 10;
  let currentShare = null;
  let shares = [];
  let feedbackTimer = null;

  const qrPanel = document.createElement('div');
  qrPanel.className = 'detail-qr hidden';

  const ttlGroup = document.createElement('span');
  ttlGroup.className = 'share-ttl-group';
  shareLeft.appendChild(ttlGroup);
  const ttlButtons = [];

  const actions = document.createElement('span');
  actions.className = 'detail-share-actions';

  const copyBtn = document.createElement('button');
  copyBtn.type = 'button';
  copyBtn.className = 'share-action';
  copyBtn.textContent = t('copyLink');

  const qrBtn = document.createElement('button');
  qrBtn.type = 'button';
  qrBtn.className = 'share-action';
  qrBtn.textContent = t('qrCode');
  qrBtn.setAttribute('aria-expanded', 'false');

  const revokeBtn = document.createElement('button');
  revokeBtn.type = 'button';
  revokeBtn.className = 'share-action danger hidden';
  revokeBtn.textContent = t('revokeShare');

  const feedback = document.createElement('span');
  feedback.className = 'share-feedback hidden';

  const ttlOptions = [
    { minutes: 10, key: 'ttl10m' },
    { minutes: 60, key: 'ttl1h' },
    { minutes: 1440, key: 'ttl24h' },
  ];

  const addShare = (share, ttlMinutes) => {
    const inferredTtl = ttlMinutes || Math.max(1, Math.round((share.expiresAt - share.createdAt) / 60000));
    const entry = {
      token: share.token,
      url: share.url || `/s/${share.token}`,
      createdAt: share.createdAt || Date.now(),
      expiresAt: share.expiresAt,
      ttlMinutes: inferredTtl,
    };
    shares = [entry, ...shares.filter((s) => s.token !== entry.token)];
    revokeBtn.classList.remove('hidden');
    return entry;
  };

  const createShare = async () => {
    const data = await apiFetch(`/api/messages/${item.id}/share`, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ ttlMinutes: selectedTtl }),
    });
    return addShare(
      {
        token: data.token,
        url: data.url,
        createdAt: Date.now(),
        expiresAt: data.expiresAt,
      },
      selectedTtl
    );
  };

  const renderShareQr = (share) => {
    const shareURL = `${location.origin}${share.url}`;
    qrPanel.innerHTML = '';

    const code = document.createElement('div');
    code.className = 'detail-qr-code';
    code.innerHTML = renderQRSvg(shareURL, { size: 92, margin: 1 });

    const info = document.createElement('div');
    info.className = 'detail-qr-info';

    const link = document.createElement('a');
    link.className = 'detail-qr-link';
    link.href = shareURL;
    link.target = '_blank';
    link.rel = 'noopener noreferrer';
    link.textContent = shareURL.replace(/^https?:\/\//, '');

    const expiry = document.createElement('div');
    expiry.className = 'detail-qr-exp';
    expiry.textContent = t('shareExpiresAt', { time: formatFullDateTime(share.expiresAt) });

    info.appendChild(link);
    info.appendChild(expiry);
    qrPanel.appendChild(code);
    qrPanel.appendChild(info);
  };

  const loadSharesQuietly = async () => {
    try {
      const data = await apiFetch(`/api/messages/${item.id}/shares`);
      for (const share of data.shares || []) {
        if (share.expiresAt <= Date.now()) continue;
        if (shares.some((s) => s.token === share.token)) continue;
        shares.push({
          token: share.token,
          url: share.url || `/s/${share.token}`,
          createdAt: share.createdAt,
          expiresAt: share.expiresAt,
          ttlMinutes: Math.max(1, Math.round((share.expiresAt - share.createdAt) / 60000)),
        });
      }
      shares.sort((a, b) => (b.createdAt || 0) - (a.createdAt || 0));
      if (shares.some((share) => share.expiresAt > Date.now())) {
        revokeBtn.classList.remove('hidden');
      }
    } catch {}
  };

  for (const option of ttlOptions) {
    const btn = document.createElement('button');
    btn.type = 'button';
    btn.className = option.minutes === 10 ? 'share-ttl-btn active' : 'share-ttl-btn';
    btn.dataset.ttl = String(option.minutes);
    btn.textContent = t(option.key);
    btn.setAttribute('aria-pressed', String(option.minutes === 10));
    btn.addEventListener('click', () => {
      selectedTtl = option.minutes;
      for (const candidate of ttlButtons) {
        const active = Number(candidate.dataset.ttl) === selectedTtl;
        candidate.classList.toggle('active', active);
        candidate.setAttribute('aria-pressed', String(active));
      }
      if (currentShare && Math.abs(currentShare.ttlMinutes - selectedTtl) > 1) {
        currentShare = null;
      }
      if (!qrPanel.classList.contains('hidden')) {
        qrPanel.classList.add('hidden');
        qrBtn.classList.remove('active');
        qrBtn.setAttribute('aria-expanded', 'false');
      }
    });
    ttlButtons.push(btn);
    ttlGroup.appendChild(btn);
  }

  copyBtn.addEventListener('click', async () => {
    copyBtn.disabled = true;
    try {
      const share = await createShare();
      currentShare = share;
      await writeClipboardText(`${location.origin}${share.url}`);
      copyBtn.innerHTML = `${ICONS.check}<span>${t('copied')}</span>`;
      copyBtn.classList.add('done');
      setTimeout(() => {
        copyBtn.textContent = t('copyLink');
        copyBtn.classList.remove('done');
      }, 1600);
    } catch (err) {
      showNotice(localizeError(err.message) || t('createShareFailed'));
    } finally {
      copyBtn.disabled = false;
    }
  });

  qrBtn.addEventListener('click', async () => {
    if (!qrPanel.classList.contains('hidden')) {
      qrPanel.classList.add('hidden');
      qrBtn.classList.remove('active');
      qrBtn.setAttribute('aria-expanded', 'false');
      return;
    }

    qrBtn.disabled = true;
    try {
      let share =
        currentShare &&
        Math.abs(currentShare.ttlMinutes - selectedTtl) <= 1 &&
        currentShare.expiresAt > Date.now()
          ? currentShare
          : shares.find(
              (candidate) =>
                candidate.expiresAt > Date.now() &&
                Math.abs(candidate.ttlMinutes - selectedTtl) <= 1
            );
      if (!share) share = await createShare();
      currentShare = share;
      renderShareQr(share);
      qrPanel.classList.remove('hidden');
      qrBtn.classList.add('active');
      qrBtn.setAttribute('aria-expanded', 'true');
    } catch (err) {
      showNotice(localizeError(err.message) || t('createShareFailed'));
    } finally {
      qrBtn.disabled = false;
    }
  });

  revokeBtn.addEventListener('click', async () => {
    revokeBtn.disabled = true;
    try {
      await apiFetch(`/api/messages/${item.id}/shares`, { method: 'DELETE' });
      shares = [];
      currentShare = null;
      qrPanel.classList.add('hidden');
      qrPanel.innerHTML = '';
      qrBtn.classList.remove('active');
      qrBtn.setAttribute('aria-expanded', 'false');
      revokeBtn.classList.add('hidden');
      feedback.innerHTML = `${ICONS.check}<span>${t('shareRevoked')}</span>`;
      feedback.classList.remove('hidden');
      feedback.classList.add('done');
      clearTimeout(feedbackTimer);
      feedbackTimer = setTimeout(() => {
        feedback.classList.add('hidden');
        feedback.classList.remove('done');
      }, 1500);
    } catch (err) {
      showNotice(localizeError(err.message) || t('createShareFailed'));
    } finally {
      revokeBtn.disabled = false;
    }
  });

  actions.appendChild(copyBtn);
  actions.appendChild(qrBtn);
  actions.appendChild(revokeBtn);
  actions.appendChild(feedback);
  block.appendChild(shareLeft);
  block.appendChild(actions);
  loadSharesQuietly();
  return { block, qrPanel };
}

/* ---------- API ---------- */
async function apiFetch(url, options = {}) {
  const headers = new Headers(options.headers || {});
  if (state.multiSpace && state.spaceId && !url.startsWith('/api/auth/')) {
    headers.set('X-Tooko-Space', state.spaceId);
  }
  const res = await fetch(url, { credentials: 'same-origin', ...options, headers });
  if (res.status === 401 && url !== '/api/auth/login') {
    handleAuthLost();
    throw new Error(t('loginAgain'));
  }
  if (res.status === 409) {
    handleSpaceChanged();
    throw new Error(t('spaceChanged'));
  }
  const data = await res.json().catch(() => ({}));
  if (!res.ok) throw new Error(localizeError(data.error) || t('requestFailed', { status: res.status }));
  return data;
}

/* ---------- Auth ---------- */
function resetWorkspaceState() {
  state.authGeneration += 1;
  state.listGeneration += 1;
  resetDragState();
  closeStoragePopover();
  disconnectWS();
  stopFallbackPoll();
  clearTimeout(state.wakeupTrailingTimer);
  state.wakeupTrailingTimer = null;
  clearTimeout(state.searchTimer);
  state.searchTimer = null;
  state.syncPendingAgain = false;
  state.loadingMore = false;
  const loadMoreResetBtn = $('load-more-btn');
  if (loadMoreResetBtn) loadMoreResetBtn.disabled = false;
  state.mutationVersion = 0;
  state.seenCreatedIds.clear();

  state.uploadQueueAborted = true;
  if (state.activeUploadXHR) {
    try { state.activeUploadXHR.abort(); } catch {}
  }
  state.activeUploadXHR = null;
  state.uploadingQueue = false;
  state.sendingText = false;

  state.items = [];
  state.itemNodes.clear();
  $('item-list').innerHTML = '';
  state.stats = null;
  state.hasMore = false;
  state.pinnedCount = 0;
  state.pinnedCollapsed = false;
  state.pinnedAutoLoadCount = 0;
  state.pinnedAutoLoadInFlight = false;
  state.deferredReorderSync = false;
  state.hasLoadedOnce = false;
  state.editingId = null;
  state.activeEditCancel = null;
  $('pinned-header').classList.add('hidden');
  $('pinned-header').innerHTML = '';
  $('todo-clear-btn').classList.add('hidden');
  $('list-subbar').classList.add('hidden');
  $('item-list').classList.remove('pinned-collapsed');

  resetDeleteConfirm();
  clearTimeout(state.clearDoneTimer);
  state.clearDoneTimer = null;
  state.clearDoneConfirm = false;
  $('todo-clear-btn').classList.remove('confirm-delete');

  if (!$('lightbox').classList.contains('hidden')) closeLightbox();
  clearPendingFiles();
  $('msg-input').value = '';
  $('upload-bar').classList.add('hidden');
  $('upload-name').textContent = '';
  $('upload-pct').textContent = '0%';
  $('upload-fill').style.width = '0%';
  state.isAdmin = false;
  state.canInvite = false;
  state.storageSpacesOpen = false;
  state.storageSummary = null;
  state.adminStorage = null;
  state.storageApplyExisting = false;
  state.storageInviteOpen = false;
  state.storageInvites = [];
  state.storageInviteLoaded = false;
  state.storageInviteDraft = { suggestedSpaceId: '', fileRetentionDays: 7, ttlHours: 24 };
  state.storageLastInviteUrl = '';
  state.storageInviteFeedback = '';
  state.storageInviteSeq = 0;
  state.storageSuspendConfirmSpace = null;
  clearTimeout(state.storageSuspendConfirmTimer);
  clearTimeout(state.storageInviteFeedbackTimer);
  state.storageSuspendConfirmTimer = null;
  state.storageInviteFeedbackTimer = null;
  $('storage-value').textContent = '0 B';
  $('cnt-all').textContent = '0';
  $('cnt-text').textContent = '0';
  $('cnt-image').textContent = '0';
  $('cnt-file').textContent = '0';
  $('cnt-todo').textContent = '0';
  syncTodoClearBar();
  syncListVisibility();
  syncSendButton();
}

function applyAuthMeta(data) {
  if (data && data.config) {
    const cfg = data.config;
    state.config = cfg;
    state.maxBatchUnlimited = Boolean(cfg.maxBatchUnlimited);
    updateStorageTitle();
  }
  state.isAdmin = Boolean(data && data.isAdmin);
  state.canInvite = Boolean(data && data.canInvite);
}

function revalidateSession() {
  if (state.revalidatePromise) return state.revalidatePromise;
  state.revalidatePromise = (async () => {
    try {
      const data = await apiFetch('/api/auth/status');
      const prevAuth = state.authenticated;
      const prevMultiSpace = state.multiSpace;
      const prevSpaceId = state.spaceId;
      const nextAuth = Boolean(data.authenticated);
      const nextMultiSpace = Boolean(data.multiSpace);
      const nextSpaceId = nextAuth && nextMultiSpace ? (data.spaceId || '') : '';

      state.authRequired = Boolean(data.authRequired);
      $('logout-btn').classList.toggle('hidden', !state.authRequired);

      const softSingleToDefault =
        prevAuth &&
        !prevMultiSpace &&
        nextAuth &&
        nextMultiSpace &&
        nextSpaceId === 'default';
      const sameWorkspace =
        (nextAuth === prevAuth && nextSpaceId === prevSpaceId) || softSingleToDefault;

      if (sameWorkspace) {
        state.authenticated = nextAuth;
        state.multiSpace = nextMultiSpace;
        state.spaceId = nextSpaceId;
        applyAuthMeta(data);
        syncSpaceBadge();
        if (state.storageOpen) refreshStoragePopover(true);
        return;
      }

      resetWorkspaceState();
      state.authenticated = nextAuth;
      state.multiSpace = nextMultiSpace;
      state.spaceId = nextSpaceId;
      applyAuthMeta(data);
      syncSpaceBadge();
      if (nextAuth) showApp();
      else showLogin();
    } catch {}
  })().finally(() => {
    state.revalidatePromise = null;
  });
  return state.revalidatePromise;
}

function handleSpaceChanged() {
  return revalidateSession();
}

async function checkAuth() {
  const shareError = new URLSearchParams(location.search).get('share_error');
  if (shareError) {
    const url = new URL(location.href);
    url.searchParams.delete('share_error');
    history.replaceState(null, '', `${url.pathname}${url.search}${url.hash}`);
    const shareErrorKey =
      {
        unauthorized: 'shareUnauthorized',
        quota_exceeded: 'shareQuotaExceeded',
        too_large: 'shareTooLarge',
        network: 'shareNetworkError',
        remark_too_large: 'remarkTooLarge',
      }[shareError] || 'shareFailed';
    showNotice(t(shareErrorKey));
  }
  try {
    const data = await apiFetch('/api/auth/status');
    state.authenticated = Boolean(data.authenticated);
    state.authRequired = Boolean(data.authRequired);
    state.multiSpace = Boolean(data.multiSpace);
    state.spaceId = state.authenticated && state.multiSpace ? (data.spaceId || '') : '';
    applyAuthMeta(data);
    $('logout-btn').classList.toggle('hidden', !state.authRequired);
    if (state.authenticated) {
      try {
        authChannel?.postMessage({ type: 'auth-changed', spaceId: state.spaceId });
      } catch {}
      showApp();
    } else {
      showLogin();
    }
  } catch (err) {
    showNotice(localizeError(err.message));
  }
}

function showLogin() {
  closeStoragePopover();
  disconnectWS();
  stopFallbackPoll();
  syncSpaceBadge();
  $('app-view').classList.add('hidden');
  $('login-view').classList.remove('hidden');
  $('login-view').setAttribute('aria-hidden', 'false');
  setTimeout(() => $('login-password').focus(), 40);
}

function showApp() {
  $('login-view').classList.add('hidden');
  $('login-view').setAttribute('aria-hidden', 'true');
  $('app-view').classList.remove('hidden');
  syncSpaceBadge();
  restoreDraft();
  syncComposerMode();
  state.pinnedCollapsed = loadPinnedCollapsed();
  loadItems({ reset: true });
  connectWS();
}

function handleAuthLost() {
  resetWorkspaceState();
  state.authenticated = false;
  state.spaceId = '';
  showLogin();
}

async function handleLoginSubmit(e) {
  e.preventDefault();
  const pw = $('login-password').value;
  const errEl = $('login-error');
  const btn = $('login-submit');
  errEl.classList.add('hidden');
  btn.disabled = true;

  try {
    await apiFetch('/api/auth/login', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ password: pw }),
    });
    $('login-password').value = '';
    await checkAuth();
    try {
      authChannel?.postMessage({ type: 'auth-changed', spaceId: state.spaceId });
    } catch {}
  } catch (err) {
    errEl.textContent = localizeError(err.message);
    errEl.classList.remove('hidden');
    $('login-password').select();
  } finally {
    btn.disabled = false;
  }
}

async function handleLogout() {
  try { await apiFetch('/api/auth/logout', { method: 'POST' }); } catch {}
  resetWorkspaceState();
  state.authenticated = false;
  state.spaceId = '';
  try {
    authChannel?.postMessage({ type: 'auth-changed' });
  } catch {}
  showLogin();
}

/* ---------- WebSocket + Zombie Heartbeat + Fallback Poll ---------- */
function setWsStatus(status) {
  const dot = $('ws-dot');
  dot.classList.remove('connected', 'offline');
  state.wsStatus = status;
  state.wsConnected = status === 'connected';
  if (status === 'connected') {
    dot.classList.add('connected');
    dot.title = t('wsLive');
    stopFallbackPoll();
  } else if (status === 'offline') {
    dot.classList.add('offline');
    dot.title = t('wsReconnecting');
    startFallbackPoll();
  } else {
    dot.title = t('wsConnecting');
    startFallbackPoll();
  }
}

function startFallbackPoll() {
  if (state.fallbackPollTimer || !state.authenticated || state.wsConnected) return;
  if (document.visibilityState !== 'visible') return;
  state.fallbackPollTimer = setInterval(() => {
    if (!state.authenticated || state.wsConnected || document.visibilityState !== 'visible') {
      stopFallbackPoll();
      return;
    }
    syncIncremental();
  }, FALLBACK_POLL_MS);
}

function stopFallbackPoll() {
  if (state.fallbackPollTimer) {
    clearInterval(state.fallbackPollTimer);
    state.fallbackPollTimer = null;
  }
}

function clearWsPingTimer() {
  if (state.wsPingTimer) {
    clearTimeout(state.wsPingTimer);
    state.wsPingTimer = null;
  }
}

function probeWebSocketAlive() {
  if (!state.authenticated) return;
  if (!state.ws || state.ws.readyState !== WebSocket.OPEN) {
    setWsStatus('offline');
    connectWS();
    return;
  }
  if (state.wsPingTimer) return; // probe already in flight

  try {
    state.ws.send('ping');
  } catch {
    forceReconnectZombieWS();
    return;
  }

  state.wsPingTimer = setTimeout(() => {
    state.wsPingTimer = null;
    forceReconnectZombieWS();
  }, WS_PING_TIMEOUT_MS);
}

function forceReconnectZombieWS() {
  setWsStatus('offline');
  disconnectWS();
  state.wsReconnectDelay = 1000;
  connectWS();
}

function connectWS() {
  disconnectWS();
  if (!state.authenticated) return;

  const proto = location.protocol === 'https:' ? 'wss:' : 'ws:';
  setWsStatus('connecting');
  const wsUrl = state.spaceId
    ? `${proto}//${location.host}/api/ws?space=${encodeURIComponent(state.spaceId)}`
    : `${proto}//${location.host}/api/ws`;
  const ws = new WebSocket(wsUrl);
  state.ws = ws;

  ws.onopen = () => {
    if (state.ws !== ws) return;
    clearWsPingTimer();
    state.wsReconnectDelay = 1000;
    setWsStatus('connected');
    if (state.hasLoadedOnce) {
      scheduleWakeupSync('ws-open');
    }
  };

  ws.onmessage = (event) => {
    if (state.ws !== ws) return;
    if (event.data === 'pong') {
      clearWsPingTimer();
      return;
    }
    try { handleWsEvent(JSON.parse(event.data)); } catch {}
  };

  ws.onclose = () => {
    if (state.ws !== ws) return;
    clearWsPingTimer();
    state.ws = null;
    setWsStatus('offline');
    if (!state.authenticated || document.visibilityState !== 'visible') return;
    clearTimeout(state.wsTimer);
    state.wsTimer = setTimeout(() => {
      state.wsReconnectDelay = Math.min(state.wsReconnectDelay * 1.6, 12000);
      connectWS();
    }, state.wsReconnectDelay);
  };

  ws.onerror = () => {
    try { ws.close(); } catch {}
  };
}

function disconnectWS() {
  clearTimeout(state.wsTimer);
  clearWsPingTimer();
  state.wsConnected = false;
  if (state.ws) {
    const old = state.ws;
    state.ws = null;
    try { old.close(); } catch {}
  }
}

/* ---------- Throttled Wakeup Incremental Sync ---------- */
function scheduleWakeupSync() {
  if (!state.authenticated) return;
  const now = Date.now();
  const elapsed = now - state.lastWakeupSyncAt;
  if (elapsed >= WAKEUP_THROTTLE_MS) {
    clearTimeout(state.wakeupTrailingTimer);
    state.wakeupTrailingTimer = null;
    state.lastWakeupSyncAt = now;
    syncIncremental();
    return;
  }
  if (!state.wakeupTrailingTimer) {
    state.wakeupTrailingTimer = setTimeout(() => {
      state.wakeupTrailingTimer = null;
      state.lastWakeupSyncAt = Date.now();
      syncIncremental();
    }, WAKEUP_THROTTLE_MS - elapsed);
  }
}

async function fetchSyncWindow(filterAtStart, queryAtStart, targetCount, gen, listGen) {
  const collected = [];
  const seen = new Set();
  let hasMore = false;
  let first = true;
  let stats = null;
  let pinnedCount = null;

  while (first || (collected.length < targetCount && hasMore)) {
    const params = new URLSearchParams();
    if (filterAtStart !== 'all') params.set('type', filterAtStart);
    if (queryAtStart) params.set('q', queryAtStart);
    if (first) {
      params.set('limit', String(Math.min(200, Math.max(50, targetCount))));
    } else {
      params.set('limit', String(Math.max(1, Math.min(200, targetCount - collected.length))));
    }
    if (collected.length > 0) {
      params.set('before', String(collected[collected.length - 1].id));
    }

    const data = await apiFetch(`/api/messages?${params.toString()}`);
    if (gen !== state.authGeneration || listGen !== state.listGeneration) return null;
    if (first) {
      stats = data.stats || null;
      if (typeof data.pinnedCount === 'number') pinnedCount = data.pinnedCount;
      first = false;
    }
    const msgs = data.messages || [];
    let added = 0;
    for (const msg of msgs) {
      if (!seen.has(msg.id)) {
        seen.add(msg.id);
        collected.push(msg);
        added += 1;
      }
    }
    hasMore = Boolean(data.hasMore);
    if (msgs.length === 0 || added === 0) break;
  }
  return { messages: collected, hasMore, stats, pinnedCount };
}

async function syncIncremental() {
  if (!state.authenticated) return;
  if (state.drag || state.syncInFlight) {
    state.syncPendingAgain = true;
    return;
  }
  state.syncInFlight = true;
  const gen = state.authGeneration;
  const listGen = state.listGeneration;
  const filterAtStart = state.filterType;
  const queryAtStart = state.searchQuery;
  const targetCount = state.items.length;
  const mutVer = state.mutationVersion;

  try {
    const result = await fetchSyncWindow(
      filterAtStart,
      queryAtStart,
      targetCount,
      gen,
      listGen
    );
    if (!result) return;
    if (mutVer !== state.mutationVersion) {
      state.syncPendingAgain = true;
      return;
    }
    if (filterAtStart !== state.filterType || queryAtStart !== state.searchQuery) return;
    if (result.stats) {
      state.stats = result.stats;
      renderStats();
    }
    if (typeof result.pinnedCount === 'number') state.pinnedCount = result.pinnedCount;
    reconcileItems(result.messages, result.hasMore);
    state.hasLoadedOnce = true;
  } catch {
    // Silent during background sync; auth loss is already handled inside apiFetch.
  } finally {
    state.syncInFlight = false;
    if (state.syncPendingAgain && !state.drag) {
      state.syncPendingAgain = false;
      syncIncremental();
    }
  }
}

function reconcileItems(freshItems, freshHasMore) {
  const list = $('item-list');
  const isGallery = state.filterType === 'image';
  const deduped = [];
  const seen = new Set();
  for (const item of freshItems) {
    if (!item || seen.has(item.id)) continue;
    seen.add(item.id);
    deduped.push(item);
  }
  const freshById = new Map(deduped.map((m) => [m.id, m]));
  const existingById = new Map(state.items.map((m) => [m.id, m]));

  for (const old of state.items) {
    if (freshById.has(old.id)) continue;
    const node = state.itemNodes.get(old.id);
    if (node) {
      node.remove();
      state.itemNodes.delete(old.id);
    }
    if (state.editingId === old.id) {
      state.editingId = null;
      state.activeEditCancel = null;
    }
  }

  const merged = [...deduped];
  merged.sort(compareItems);

  // Create new nodes & replace changed nodes in-place (never touching unchanged nodes/images).
  for (const item of merged) {
    const prev = existingById.get(item.id);
    const oldNode = state.itemNodes.get(item.id);

    if (!oldNode) {
      const node = buildItemNode(item, isGallery);
      state.itemNodes.set(item.id, node);
    } else if (prev && itemSignature(prev) !== itemSignature(item)) {
      if (state.editingId === item.id) {
        // Preserve active inline editor for this text item.
        continue;
      }
      const newNode = buildItemNode(item, isGallery);
      oldNode.replaceWith(newNode);
      state.itemNodes.set(item.id, newNode);
    }
  }

  // Reconcile DOM order from tail to head so upward and downward moves never suffer index shift,
  // while untouched nodes already in position are never moved or detached.
  let afterNode = null;
  for (let i = merged.length - 1; i >= 0; i--) {
    const node = state.itemNodes.get(merged[i].id);
    if (!node) continue;
    if (node.parentNode !== list || node.nextElementSibling !== afterNode) {
      list.insertBefore(node, afterNode);
    }
    afterNode = node;
  }

  state.items = merged;
  state.hasMore = freshHasMore;
  syncListVisibility();
  syncPinnedHeader();
}

/* ---------- WebSocket Events ---------- */
function matchesCurrentFilter(item) {
  if (state.filterType === 'todo') {
    if (!item.isTodo) return false;
  } else if (state.filterType !== 'all' && item.type !== state.filterType) {
    return false;
  }
  if (state.searchQuery) {
    const q = state.searchQuery.toLowerCase();
    if (
      (item.content || '').toLowerCase().includes(q) ||
      (item.fileName || '').toLowerCase().includes(q)
    ) {
      return true;
    }
    return (item.attachments || []).some((att) =>
      (att.fileName || '').toLowerCase().includes(q)
    );
  }
  return true;
}

function applyStatDelta(item, sign) {
  if (!state.stats || !item) return;
  state.stats.totalMessages = Math.max(0, state.stats.totalMessages + sign);
  state.stats.totalBytes = Math.max(0, state.stats.totalBytes + sign * (item.fileSize || 0));
  if (item.type === 'text') state.stats.textCount = Math.max(0, state.stats.textCount + sign);
  else if (item.type === 'image') state.stats.imageCount = Math.max(0, state.stats.imageCount + sign);
  else if (item.type === 'file') state.stats.fileCount = Math.max(0, state.stats.fileCount + sign);
  if (item.isTodo) {
    state.stats.todoCount = Math.max(0, (state.stats.todoCount || 0) + sign);
    if (item.completed) {
      state.stats.todoDoneCount = Math.max(0, (state.stats.todoDoneCount || 0) + sign);
    }
  }
  renderStats();
}

function handleWsEvent(env) {
  if (!env || !env.event) return;
  if (env.event === 'message:created' && env.data) {
    const added = insertItemIncrementally(env.data);
    if (added && document.hidden) {
      document.title = '• Tooko';
    }
    if (state.storageOpen && itemHasStoredAttachments(env.data)) {
      refreshStoragePopover(true);
    }
  } else if (env.event === 'message:updated' && env.data) {
    const prev = state.items.find((m) => m.id === env.data.id);
    updateItemIncrementally(env.data);
    if (
      state.storageOpen &&
      (itemHasStoredAttachments(prev) || itemHasStoredAttachments(env.data))
    ) {
      refreshStoragePopover(true);
    }
  } else if (env.event === 'message:deleted' && env.data) {
    removeItemIncrementally(env.data.id);
    if (state.storageOpen) refreshStoragePopover(true);
  } else if (env.event === 'messages:cleaned' && env.data && Array.isArray(env.data.ids)) {
    state.mutationVersion += 1;
    for (const id of env.data.ids) removeItemIncrementally(id, true);
    refreshStatsQuietly();
    if (state.storageOpen) refreshStoragePopover(true);
  } else if (env.event === 'messages:reordered') {
    if (state.drag) {
      state.deferredReorderSync = true;
    } else {
      scheduleWakeupSync();
    }
  } else if (env.event === 'storage:changed') {
    refreshStatsQuietly();
    if (state.storageOpen) refreshStoragePopover(true);
  } else if (env.event === 'policy:changed') {
    revalidateSession().then(() => {
      syncIncremental();
      refreshStatsQuietly();
      if (state.storageOpen) refreshStoragePopover(true);
    });
  } else if (env.event === 'spaces:changed') {
    revalidateSession({ softUpgrade: true }).then(() => {
      if (!state.storageOpen) return;
      refreshStoragePopover(true);
      refreshStorageInvites(true);
    });
  }
}

/* ---------- Initial Load & Incremental Helpers ---------- */
async function loadItems({ reset = false, before = 0 } = {}) {
  if (!reset && state.loadingMore) return;
  if (reset) {
    state.listGeneration += 1;
    state.seenCreatedIds.clear();
    state.pinnedAutoLoadCount = 0;
    state.pinnedAutoLoadInFlight = false;
    state.loadingMore = false;
    const loadMoreBtn = $('load-more-btn');
    if (loadMoreBtn) loadMoreBtn.disabled = false;
  } else {
    state.loadingMore = true;
    const loadMoreBtn = $('load-more-btn');
    if (loadMoreBtn) loadMoreBtn.disabled = true;
  }
  const gen = state.authGeneration;
  const listGen = state.listGeneration;
  const mutVerAtStart = state.mutationVersion;
  const params = new URLSearchParams();
  if (state.filterType !== 'all') params.set('type', state.filterType);
  if (state.searchQuery) params.set('q', state.searchQuery);
  if (before > 0) params.set('before', String(before));
  params.set('limit', '50');

  try {
    const data = await apiFetch(`/api/messages?${params.toString()}`);
    if (gen !== state.authGeneration || listGen !== state.listGeneration) return;
    if (reset && mutVerAtStart !== state.mutationVersion) {
      syncIncremental();
      return;
    }
    state.hasMore = Boolean(data.hasMore);
    if (typeof data.pinnedCount === 'number') state.pinnedCount = data.pinnedCount;
    state.stats = data.stats || null;
    state.hasLoadedOnce = true;
    renderStats();

    if (reset) {
      state.editingId = null;
      state.items = data.messages || [];
      renderAllItems();
    } else {
      const older = (data.messages || []).filter((m) => !state.itemNodes.has(m.id));
      if (older.length > 0) {
        state.mutationVersion += 1;
        state.items.push(...older);
        appendItemsIncrementally(older);
      } else {
        syncPinnedHeader();
      }
      $('load-more-wrap').classList.toggle('hidden', !state.hasMore);
    }
  } catch (err) {
    if (gen !== state.authGeneration || listGen !== state.listGeneration) return;
    showNotice(err.message);
  } finally {
    if (!reset && gen === state.authGeneration && listGen === state.listGeneration) {
      state.loadingMore = false;
      const loadMoreBtn = $('load-more-btn');
      if (loadMoreBtn) loadMoreBtn.disabled = false;
    }
  }
}

async function refreshStatsQuietly() {
  const gen = state.authGeneration;
  try {
    const data = await apiFetch('/api/messages?limit=1');
    if (gen !== state.authGeneration) return;
    if (data.stats) {
      state.stats = data.stats;
      renderStats();
    }
  } catch {}
}

function renderStats() {
  if (!state.stats) return;
  $('storage-value').textContent = formatBytes(state.stats.totalBytes);
  $('cnt-all').textContent = String(state.stats.totalMessages);
  $('cnt-text').textContent = String(state.stats.textCount);
  $('cnt-image').textContent = String(state.stats.imageCount);
  $('cnt-file').textContent = String(state.stats.fileCount);
  $('cnt-todo').textContent = String(state.stats.todoCount || 0);
  syncTodoClearBar();
}

function syncListSubbar() {
  const subbar = $('list-subbar');
  const pinned = $('pinned-header');
  const clear = $('todo-clear-btn');
  if (!subbar || !pinned || !clear) return;
  const hasVisibleChild =
    !pinned.classList.contains('hidden') || !clear.classList.contains('hidden');
  subbar.classList.toggle('hidden', !hasVisibleChild);
}

function syncTodoClearBar() {
  const btn = $('todo-clear-btn');
  const doneCount = (state.stats && state.stats.todoDoneCount) || 0;
  const show = state.filterType === 'todo' && doneCount > 0;
  btn.classList.toggle('hidden', !show);
  if (show) {
    btn.textContent = state.clearDoneConfirm
      ? t('confirmClear')
      : t('clearCompleted', { n: doneCount });
  }
  syncListSubbar();
}

function syncComposerMode() {
  $('msg-input').placeholder = t('composerPlaceholder');
  const todoBtn = $('send-todo-btn');
  const sendBtn = $('send-btn');
  todoBtn.classList.remove('hidden');
  todoBtn.title = t('todoTitle');
  todoBtn.setAttribute('aria-label', todoBtn.title);
  todoBtn.innerHTML = `${ICONS.toTodo}<span>${t('todo')}</span>`;
  sendBtn.textContent = t('send');
}

function syncListVisibility() {
  const list = $('item-list');
  const empty = $('empty-state');
  const hasItems = state.items.length > 0;
  list.classList.toggle('hidden', !hasItems);
  empty.classList.toggle('hidden', hasItems);
  if (!hasItems) {
    empty.textContent = t(
      state.searchQuery || state.filterType !== 'all' ? 'noMatches' : 'noItems'
    );
  }
  $('load-more-wrap').classList.toggle('hidden', !state.hasMore);
}

function renderAllItems() {
  const list = $('item-list');
  const isGallery = state.filterType === 'image';
  state.editingId = null;
  state.activeEditCancel = null;
  list.classList.toggle('gallery-mode', isGallery);
  list.innerHTML = '';
  state.itemNodes.clear();

  const frag = document.createDocumentFragment();
  for (const item of state.items) {
    const node = buildItemNode(item, isGallery);
    state.itemNodes.set(item.id, node);
    frag.appendChild(node);
  }
  list.appendChild(frag);
  syncListVisibility();
  syncPinnedHeader();
}

function insertItemIncrementally(item) {
  if (
    state.seenCreatedIds.has(item.id) ||
    state.itemNodes.has(item.id) ||
    state.items.some((m) => m.id === item.id)
  ) {
    return false;
  }
  state.mutationVersion += 1;
  state.seenCreatedIds.add(item.id);
  if (state.seenCreatedIds.size > 500) {
    const oldest = state.seenCreatedIds.values().next().value;
    state.seenCreatedIds.delete(oldest);
  }
  applyStatDelta(item, 1);
  if (!matchesCurrentFilter(item)) return true;
  if (item.pinned && !item.completed) {
    state.pinnedCount = (Number(state.pinnedCount) || 0) + 1;
  }

  state.items.push(item);
  state.items.sort(compareItems);
  const idx = state.items.findIndex((m) => m.id === item.id);

  const isGallery = state.filterType === 'image';
  const node = buildItemNode(item, isGallery);
  state.itemNodes.set(item.id, node);

  const list = $('item-list');
  list.insertBefore(node, list.children[idx] || null);
  syncListVisibility();
  syncPinnedHeader();
  return true;
}

function updateItemIncrementally(updated) {
  state.mutationVersion += 1;
  const idx = state.items.findIndex((m) => m.id === updated.id);
  const prev = idx >= 0 ? state.items[idx] : null;
  const matches = matchesCurrentFilter(updated);
  if (prev) {
    const wasPinnedActive =
      matchesCurrentFilter(prev) && Boolean(prev.pinned) && !prev.completed;
    const isPinnedActive = matches && Boolean(updated.pinned) && !updated.completed;
    if (wasPinnedActive && !isPinnedActive) {
      state.pinnedCount = Math.max(0, (Number(state.pinnedCount) || 0) - 1);
    } else if (!wasPinnedActive && isPinnedActive) {
      state.pinnedCount = (Number(state.pinnedCount) || 0) + 1;
    }
  }

  // Keep stats accurate when type, todo flag, or completed state changes.
  if (
    prev &&
    (prev.type !== updated.type ||
      Boolean(prev.isTodo) !== Boolean(updated.isTodo) ||
      Boolean(prev.completed) !== Boolean(updated.completed))
  ) {
    applyStatDelta(prev, -1);
    applyStatDelta(updated, 1);
  } else if (!prev) {
    refreshStatsQuietly();
  }

  if (idx < 0) {
    if (matches) {
      state.items.push(updated);
      state.items.sort(compareItems);
      const targetIdx = state.items.findIndex((m) => m.id === updated.id);
      const node = buildItemNode(updated, state.filterType === 'image');
      state.itemNodes.set(updated.id, node);
      const list = $('item-list');
      list.insertBefore(node, list.children[targetIdx] || null);
      syncListVisibility();
      syncPinnedHeader();
    }
    return;
  }

  if (!matches) {
    state.items.splice(idx, 1);
    const oldNode = state.itemNodes.get(updated.id);
    if (oldNode) oldNode.remove();
    state.itemNodes.delete(updated.id);
    if (state.editingId === updated.id) {
      state.editingId = null;
      state.activeEditCancel = null;
    }
    syncListVisibility();
    syncPinnedHeader();
    return;
  }

  if (state.editingId === updated.id) {
    state.items[idx] = updated;
    state.items.sort(compareItems);
    syncPinnedHeader();
    return;
  }

  if (itemSignature(state.items[idx]) === itemSignature(updated)) {
    return;
  }

  state.items[idx] = updated;
  state.items.sort(compareItems);
  const nextIdx = state.items.findIndex((m) => m.id === updated.id);

  const oldNode = state.itemNodes.get(updated.id);
  const newNode = buildItemNode(updated, state.filterType === 'image');
  state.itemNodes.set(updated.id, newNode);

  const list = $('item-list');
  if (oldNode) {
    oldNode.replaceWith(newNode);
  }
  const nextItem = state.items[nextIdx + 1];
  const afterNode = nextItem ? state.itemNodes.get(nextItem.id) : null;
  if (newNode.parentNode !== list || newNode.nextElementSibling !== afterNode) {
    list.insertBefore(newNode, afterNode || null);
  }
  syncListVisibility();
  syncPinnedHeader();
}

function appendItemsIncrementally(items) {
  const isGallery = state.filterType === 'image';
  const frag = document.createDocumentFragment();
  for (const item of items) {
    const node = buildItemNode(item, isGallery);
    state.itemNodes.set(item.id, node);
    frag.appendChild(node);
  }
  $('item-list').appendChild(frag);
  syncListVisibility();
  syncPinnedHeader();
}

function removeItemIncrementally(id, skipStat = false) {
  state.mutationVersion += 1;
  const idx = state.items.findIndex((m) => m.id === id);
  const removed = idx >= 0 ? state.items[idx] : null;
  if (removed && matchesCurrentFilter(removed) && removed.pinned && !removed.completed) {
    state.pinnedCount = Math.max(0, (Number(state.pinnedCount) || 0) - 1);
  }
  if (idx >= 0) state.items.splice(idx, 1);

  const node = state.itemNodes.get(id);
  if (node) {
    node.remove();
    state.itemNodes.delete(id);
  }
  if (state.editingId === id) {
    state.editingId = null;
    state.activeEditCancel = null;
  }

  if (!skipStat) {
    if (removed) applyStatDelta(removed, -1);
    else refreshStatsQuietly();
  }
  syncListVisibility();
  syncPinnedHeader();
}

/* ---------- Node Builders ---------- */
function buildItemNode(item, isGallery) {
  if (isGallery) return buildGalleryNode(item);
  if (item.type === 'text') return buildTextRow(item);
  const atts = getAttachments(item);
  if (atts.length > 1) {
    return atts.every(isAttachmentImage) ? buildImageRow(item) : buildFileRow(item);
  }
  if (item.type === 'image') return buildImageRow(item);
  return buildFileRow(item);
}

function makeTodoCheckbox(item) {
  const checkBtn = document.createElement('button');
  checkBtn.type = 'button';
  checkBtn.className = item.completed ? 'todo-check checked' : 'todo-check';
  checkBtn.title = t(item.completed ? 'markUndone' : 'markDone');
  checkBtn.setAttribute('aria-label', checkBtn.title);
  checkBtn.setAttribute('aria-pressed', String(Boolean(item.completed)));
  if (item.completed) checkBtn.innerHTML = ICONS.check;
  checkBtn.addEventListener('click', (e) => {
    e.stopPropagation();
    handleToggleTodo(item.id, !item.completed, checkBtn);
  });
  return checkBtn;
}

function buildCaptionRow(captionText) {
  const wrap = document.createElement('div');
  wrap.className = 'caption-row';

  const txt = document.createElement('div');
  txt.className = 'caption-text';
  txt.appendChild(linkifyToFragment(captionText));
  wrap.appendChild(txt);

  const btn = document.createElement('button');
  btn.type = 'button';
  btn.className = 'caption-copy';
  btn.innerHTML = ICONS.copy;
  btn.title = t('copyNote');
  btn.setAttribute('aria-label', t('copyNote'));
  btn.addEventListener('click', (e) => {
    e.stopPropagation();
    copyTextSilent(captionText, btn);
  });
  wrap.appendChild(btn);
  return wrap;
}

function createTextExpandButton(content) {
  const expBtn = document.createElement('button');
  expBtn.type = 'button';
  expBtn.className = 'text-btn text-expand-btn';
  expBtn.textContent = t('expand');
  expBtn.addEventListener('click', (e) => {
    e.stopPropagation();
    const collapsed = content.classList.toggle('collapsed');
    expBtn.textContent = t(collapsed ? 'expand' : 'collapse');
  });
  return expBtn;
}

function buildTextRow(item) {
  const row = document.createElement('article');
  const kindCls = item.isTodo ? 'kind-todo' : 'kind-text';
  row.className = itemClassNames(item, 'item-row', 'text-row', kindCls);
  row.dataset.id = String(item.id);

  const content = document.createElement('div');
  content.className = 'text-content';
  if (!item.isTodo && looksLikeCodeBlock(item.content)) {
    content.classList.add('mono-block');
    content.textContent = item.content;
  } else {
    content.appendChild(linkifyToFragment(item.content));
  }

  const lines = item.content.split('\n').length;
  const isLong = lines > 5 || item.content.length > 320;
  if (isLong) content.classList.add('collapsed');
  const expandBtn = isLong ? createTextExpandButton(content) : null;

  let editTarget = content;
  if (item.isTodo) {
    const body = document.createElement('div');
    body.className = 'todo-body';
    body.appendChild(makeTodoCheckbox(item));

    const main = document.createElement('div');
    main.className = 'todo-main';
    main.appendChild(content);
    if (expandBtn) main.appendChild(expandBtn);
    body.appendChild(main);
    row.appendChild(body);
    editTarget = body;
  } else {
    row.appendChild(content);
    if (expandBtn) row.appendChild(expandBtn);
  }

  const foot = document.createElement('div');
  foot.className = 'row-foot';

  const meta = document.createElement('span');
  meta.className = 'row-meta';
  meta.appendChild(buildMetaLine(item, [t('chars', { n: countChars(item.content) })]));
  attachDetailToggle(row, meta, item);
  foot.appendChild(meta);

  const actions = document.createElement('span');
  actions.className = 'row-actions';

  const copyBtn = document.createElement('button');
  copyBtn.type = 'button';
  copyBtn.className = 'act-icon primary';
  copyBtn.dataset.action = 'copy';
  copyBtn.innerHTML = ICONS.copy;
  copyBtn.title = t('copy');
  copyBtn.setAttribute('aria-label', t('copy'));
  copyBtn.addEventListener('click', () => copyTextSilent(item.content, copyBtn));
  actions.appendChild(copyBtn);

  const editBtn = document.createElement('button');
  editBtn.type = 'button';
  editBtn.className = 'act-icon';
  editBtn.innerHTML = ICONS.edit;
  editBtn.title = t('edit');
  editBtn.setAttribute('aria-label', t('edit'));
  editBtn.addEventListener('click', () => startInlineEdit(item, row, editTarget, foot));
  actions.appendChild(editBtn);

  actions.appendChild(makePinBtn(item));
  actions.appendChild(makeShareBtn(item.id));
  actions.appendChild(makeDeleteBtn(item.id));
  foot.appendChild(actions);
  row.appendChild(foot);
  return row;
}

function buildTodoNoteContent(text) {
  const content = document.createElement('div');
  content.className = 'text-content';
  content.appendChild(linkifyToFragment(text));
  const lines = text.split('\n').length;
  const isLong = lines > 5 || text.length > 320;
  if (isLong) content.classList.add('collapsed');
  return { content, isLong };
}

function makeMultiImageThumb(item, att, extraClass = '') {
  const img = document.createElement('img');
  img.className = extraClass ? `image-thumb ${extraClass}` : 'image-thumb';
  img.src = attachmentUrl(item.id, att);
  img.alt = att.fileName || t('image');
  img.title = att.fileName || '';
  img.loading = 'lazy';
  img.addEventListener('click', (e) => {
    e.stopPropagation();
    openLightbox(item.id, att.id || 0);
  });
  return img;
}

function buildMultiAttachmentList(item, atts) {
  const list = document.createElement('div');
  list.className = 'multi-att-list';

  for (const att of atts) {
    const row = document.createElement('div');
    row.className = 'multi-att-item';

    const image = isAttachmentImage(att);
    if (image) {
      row.appendChild(makeMultiImageThumb(item, att, 'multi-att-media'));
    } else {
      const ext = document.createElement('a');
      ext.className = 'file-ext multi-att-media';
      ext.href = attachmentUrl(item.id, att, true);
      ext.download = att.fileName || 'file';
      ext.textContent = fileExtLabel(att.fileName);
      ext.title = t('download');
      ext.setAttribute('aria-label', t('download'));
      row.appendChild(ext);
    }

    const info = document.createElement('div');
    info.className = 'multi-att-info';

    const name = document.createElement(image ? 'span' : 'a');
    name.className = 'multi-att-name';
    name.textContent = att.fileName || t(image ? 'image' : 'untitledFile');
    name.title = att.fileName || '';
    if (image) {
      name.addEventListener('click', () => openLightbox(item.id, att.id || 0));
    } else {
      name.href = attachmentUrl(item.id, att, true);
      name.download = att.fileName || 'file';
    }
    info.appendChild(name);

    const size = document.createElement('span');
    size.className = 'multi-att-size';
    size.textContent = formatBytes(att.fileSize || 0);
    info.appendChild(size);

    row.appendChild(info);
    list.appendChild(row);
  }
  return list;
}

function buildAttachmentDownloadList(item, atts) {
  const wrap = document.createElement('div');
  wrap.className = 'att-download-list';

  const heading = document.createElement('div');
  heading.className = 'att-download-title';
  heading.textContent = t('downloadAttachments');
  wrap.appendChild(heading);

  for (const att of atts) {
    const link = document.createElement('a');
    link.className = 'att-download-item';
    link.href = attachmentUrl(item.id, att, true);
    link.download = att.fileName || 'file';

    const name = document.createElement('span');
    name.className = 'att-download-name';
    name.textContent = att.fileName || t('untitledFile');
    link.appendChild(name);

    const size = document.createElement('span');
    size.className = 'att-download-size';
    size.textContent = formatBytes(att.fileSize || 0);
    link.appendChild(size);

    const icon = document.createElement('span');
    icon.className = 'att-download-icon';
    icon.innerHTML = ICONS.download;
    link.appendChild(icon);

    wrap.appendChild(link);
  }
  return wrap;
}

function makeMultiDownloadBtn(foot, item, atts) {
  const btn = document.createElement('button');
  btn.type = 'button';
  btn.className = 'act-icon';
  btn.innerHTML = ICONS.download;
  btn.title = t('downloadAttachments');
  btn.setAttribute('aria-label', t('downloadAttachments'));
  btn.setAttribute('aria-expanded', 'false');

  let list = null;
  btn.addEventListener('click', (e) => {
    e.stopPropagation();
    if (!list) {
      list = buildAttachmentDownloadList(item, atts);
      list.classList.add('hidden');
      foot.insertAdjacentElement('afterend', list);
    }
    const hidden = list.classList.toggle('hidden');
    btn.setAttribute('aria-expanded', String(!hidden));
    btn.classList.toggle('done', !hidden);
  });
  return btn;
}

function buildMultiImageRow(item, atts) {
  const row = document.createElement('article');
  const kindCls = item.isTodo ? 'kind-todo' : 'kind-image';
  row.className = itemClassNames(item, 'item-row', 'image-row', 'multi-image-row', kindCls);
  row.dataset.id = String(item.id);

  const hasTodoNote = Boolean(item.isTodo && item.content && item.content.trim());
  let noteContent = null;
  let isLongNote = false;

  const strip = document.createElement('div');
  strip.className = 'multi-thumb-strip';
  for (const att of atts) {
    strip.appendChild(makeMultiImageThumb(item, att));
  }

  if (hasTodoNote) {
    const body = document.createElement('div');
    body.className = 'todo-body';
    body.appendChild(makeTodoCheckbox(item));

    const main = document.createElement('div');
    main.className = 'todo-main';

    const built = buildTodoNoteContent(item.content);
    noteContent = built.content;
    isLongNote = built.isLong;
    main.appendChild(noteContent);
    if (isLongNote) main.appendChild(createTextExpandButton(noteContent));
    main.appendChild(strip);

    body.appendChild(main);
    row.appendChild(body);
  } else {
    const body = document.createElement('div');
    body.className = 'multi-image-body';
    if (item.isTodo) body.appendChild(makeTodoCheckbox(item));
    body.appendChild(strip);
    row.appendChild(body);

    if (item.content) {
      row.appendChild(buildCaptionRow(item.content));
    }
  }

  const foot = document.createElement('div');
  foot.className = 'row-foot';

  const meta = document.createElement('span');
  meta.className = 'row-meta';
  const totalSize = atts.reduce((sum, att) => sum + (att.fileSize || 0), 0);
  meta.appendChild(buildMetaLine(item, [formatBytes(totalSize)]));
  attachDetailToggle(row, meta, item);
  foot.appendChild(meta);

  const actions = document.createElement('span');
  actions.className = 'row-actions';

  const copyBtn = document.createElement('button');
  copyBtn.type = 'button';
  copyBtn.className = 'act-icon primary';
  copyBtn.innerHTML = ICONS.copy;
  if (hasTodoNote) {
    copyBtn.dataset.action = 'copy';
    copyBtn.title = t('copyText');
    copyBtn.setAttribute('aria-label', t('copyText'));
    copyBtn.addEventListener('click', () => copyTextSilent(item.content, copyBtn));
  } else {
    copyBtn.title = t('copyImage');
    copyBtn.setAttribute('aria-label', t('copyImage'));
    copyBtn.addEventListener('click', () => copyImageSilent(item.id, copyBtn, atts[0]));
  }
  actions.appendChild(copyBtn);

  actions.appendChild(makeMultiDownloadBtn(foot, item, atts));
  actions.appendChild(makePinBtn(item));
  actions.appendChild(makeShareBtn(item.id));
  actions.appendChild(makeDeleteBtn(item.id));
  foot.appendChild(actions);
  row.appendChild(foot);
  return row;
}

function buildMultiFileRow(item, atts) {
  const row = document.createElement('article');
  const kindCls = item.isTodo ? 'kind-todo' : 'kind-file';
  row.className = itemClassNames(item, 'item-row', 'file-row', 'multi-file-row', kindCls);
  row.dataset.id = String(item.id);

  const hasTodoNote = Boolean(item.isTodo && item.content && item.content.trim());
  let noteContent = null;
  let isLongNote = false;
  const list = buildMultiAttachmentList(item, atts);

  if (hasTodoNote) {
    const body = document.createElement('div');
    body.className = 'todo-body';
    body.appendChild(makeTodoCheckbox(item));

    const main = document.createElement('div');
    main.className = 'todo-main';

    const built = buildTodoNoteContent(item.content);
    noteContent = built.content;
    isLongNote = built.isLong;
    main.appendChild(noteContent);
    if (isLongNote) main.appendChild(createTextExpandButton(noteContent));
    main.appendChild(list);

    body.appendChild(main);
    row.appendChild(body);
  } else {
    if (item.isTodo) {
      const wrap = document.createElement('div');
      wrap.className = 'multi-file-todo-row';
      wrap.appendChild(makeTodoCheckbox(item));
      wrap.appendChild(list);
      row.appendChild(wrap);
    } else {
      row.appendChild(list);
    }

    if (item.content) {
      row.appendChild(buildCaptionRow(item.content));
    }
  }

  const foot = document.createElement('div');
  foot.className = 'row-foot';

  const meta = document.createElement('span');
  meta.className = 'row-meta';
  const totalSize = atts.reduce((sum, att) => sum + (att.fileSize || 0), 0);
  meta.appendChild(buildMetaLine(item, [formatBytes(totalSize)]));
  attachDetailToggle(row, meta, item);
  foot.appendChild(meta);

  const actions = document.createElement('span');
  actions.className = 'row-actions';

  const copyBtn = document.createElement('button');
  copyBtn.type = 'button';
  copyBtn.className = 'act-icon primary';
  copyBtn.innerHTML = ICONS.copy;
  if (hasTodoNote) {
    copyBtn.dataset.action = 'copy';
    copyBtn.title = t('copyText');
    copyBtn.setAttribute('aria-label', t('copyText'));
    copyBtn.addEventListener('click', () => copyTextSilent(item.content, copyBtn));
  } else {
    const first = atts[0];
    const copyTitle = t(
      isAttachmentImage(first)
        ? 'copyImage'
        : isTextReadableFile(item, first)
          ? 'copyFileContent'
          : 'copyFilename'
    );
    copyBtn.title = copyTitle;
    copyBtn.setAttribute('aria-label', copyTitle);
    copyBtn.addEventListener('click', () => {
      if (isAttachmentImage(first)) copyImageSilent(item.id, copyBtn, first);
      else copyFileSilent(item, copyBtn, first);
    });
  }
  actions.appendChild(copyBtn);

  actions.appendChild(makeMultiDownloadBtn(foot, item, atts));
  actions.appendChild(makePinBtn(item));
  actions.appendChild(makeShareBtn(item.id));
  actions.appendChild(makeDeleteBtn(item.id));
  foot.appendChild(actions);
  row.appendChild(foot);
  return row;
}

function buildFileRow(item) {
  const atts = getAttachments(item);
  if (atts.length > 1) return buildMultiFileRow(item, atts);

  const row = document.createElement('article');
  const kindCls = item.isTodo ? 'kind-todo' : 'kind-file';
  row.className = itemClassNames(item, 'item-row', kindCls);
  row.dataset.id = String(item.id);

  const hasTodoNote = Boolean(item.isTodo && item.content && item.content.trim());
  let noteContent = null;
  let isLongNote = false;

  if (hasTodoNote) {
    const body = document.createElement('div');
    body.className = 'todo-body';
    body.appendChild(makeTodoCheckbox(item));

    const main = document.createElement('div');
    main.className = 'todo-main';

    const built = buildTodoNoteContent(item.content);
    noteContent = built.content;
    isLongNote = built.isLong;
    main.appendChild(noteContent);
    if (isLongNote) main.appendChild(createTextExpandButton(noteContent));

    const hit = document.createElement('a');
    hit.className = 'todo-attachment todo-file-hit';
    hit.href = fileUrl(item.id, true);
    hit.download = item.fileName || 'file';

    const ext = document.createElement('div');
    ext.className = 'file-ext';
    ext.textContent = fileExtLabel(item.fileName);

    const name = document.createElement('div');
    name.className = 'todo-attachment-name';
    name.textContent = item.fileName || t('untitledFile');
    name.title = item.fileName || '';

    hit.appendChild(ext);
    hit.appendChild(name);
    main.appendChild(hit);
    body.appendChild(main);
    row.appendChild(body);
  } else {
    const hit = document.createElement('a');
    hit.className = 'file-hit';
    hit.href = fileUrl(item.id, true);
    hit.download = item.fileName || 'file';

    const ext = document.createElement('div');
    ext.className = 'file-ext';
    ext.textContent = fileExtLabel(item.fileName);

    const info = document.createElement('div');
    info.className = 'file-info';

    const name = document.createElement('div');
    name.className = 'file-name';
    name.textContent = item.fileName || t('untitledFile');
    name.title = item.fileName || '';

    info.appendChild(name);
    hit.appendChild(ext);
    hit.appendChild(info);

    if (item.isTodo) {
      const wrap = document.createElement('div');
      wrap.className = 'file-todo-row';
      wrap.appendChild(makeTodoCheckbox(item));
      wrap.appendChild(hit);
      row.appendChild(wrap);
    } else {
      row.appendChild(hit);
    }

    if (item.content) {
      row.appendChild(buildCaptionRow(item.content));
    }
  }

  const foot = document.createElement('div');
  foot.className = 'row-foot';

  const meta = document.createElement('span');
  meta.className = 'row-meta';
  meta.appendChild(buildMetaLine(item, [formatBytes(item.fileSize)]));
  attachDetailToggle(row, meta, item);
  foot.appendChild(meta);

  const actions = document.createElement('span');
  actions.className = 'row-actions';

  const copyFileBtn = document.createElement('button');
  copyFileBtn.type = 'button';
  copyFileBtn.className = 'act-icon primary';
  copyFileBtn.innerHTML = ICONS.copy;
  if (hasTodoNote) {
    copyFileBtn.dataset.action = 'copy';
    copyFileBtn.title = t('copyText');
    copyFileBtn.setAttribute('aria-label', t('copyText'));
    copyFileBtn.addEventListener('click', () => copyTextSilent(item.content, copyFileBtn));
  } else {
    const copyTitle = t(isTextReadableFile(item) ? 'copyFileContent' : 'copyFilename');
    copyFileBtn.title = copyTitle;
    copyFileBtn.setAttribute('aria-label', copyTitle);
    copyFileBtn.addEventListener('click', () => copyFileSilent(item, copyFileBtn));
  }
  actions.appendChild(copyFileBtn);

  const dl = document.createElement('a');
  dl.className = 'act-icon';
  dl.href = fileUrl(item.id, true);
  dl.download = item.fileName || 'file';
  dl.innerHTML = ICONS.download;
  dl.title = t('download');
  dl.setAttribute('aria-label', t('download'));
  actions.appendChild(dl);

  actions.appendChild(makePinBtn(item));
  actions.appendChild(makeShareBtn(item.id));
  actions.appendChild(makeDeleteBtn(item.id));
  foot.appendChild(actions);
  row.appendChild(foot);
  return row;
}

function buildImageRow(item) {
  const atts = getAttachments(item);
  if (atts.length > 1 && atts.every(isAttachmentImage)) {
    return buildMultiImageRow(item, atts);
  }

  const row = document.createElement('article');
  const kindCls = item.isTodo ? 'kind-todo' : 'kind-image';
  row.className = itemClassNames(item, 'item-row', kindCls);
  row.dataset.id = String(item.id);

  const hasTodoNote = Boolean(item.isTodo && item.content && item.content.trim());
  let noteContent = null;
  let isLongNote = false;

  if (hasTodoNote) {
    const body = document.createElement('div');
    body.className = 'todo-body';
    body.appendChild(makeTodoCheckbox(item));

    const main = document.createElement('div');
    main.className = 'todo-main';

    const built = buildTodoNoteContent(item.content);
    noteContent = built.content;
    isLongNote = built.isLong;
    main.appendChild(noteContent);
    if (isLongNote) main.appendChild(createTextExpandButton(noteContent));

    const att = document.createElement('div');
    att.className = 'todo-attachment';

    const img = document.createElement('img');
    img.className = 'image-thumb';
    img.src = fileUrl(item.id);
    img.alt = item.fileName || t('image');
    img.loading = 'lazy';
    img.addEventListener('click', () => openLightbox(item.id));
    att.appendChild(img);

    const name = document.createElement('div');
    name.className = 'todo-attachment-name todo-image-name';
    name.textContent = item.fileName || t('image');
    name.title = item.fileName || '';
    name.addEventListener('click', () => openLightbox(item.id));
    att.appendChild(name);

    main.appendChild(att);
    body.appendChild(main);
    row.appendChild(body);
  } else {
    const body = document.createElement('div');
    body.className = 'image-body';

    if (item.isTodo) {
      body.appendChild(makeTodoCheckbox(item));
    }

    const hit = document.createElement('div');
    hit.className = 'image-hit';

    const img = document.createElement('img');
    img.className = 'image-thumb';
    img.src = fileUrl(item.id);
    img.alt = item.fileName || t('image');
    img.loading = 'lazy';
    img.addEventListener('click', () => openLightbox(item.id));
    hit.appendChild(img);

    const main = document.createElement('div');
    main.className = 'image-main';

    const title = document.createElement('div');
    title.className = 'image-title';
    title.textContent = item.fileName || t('image');
    title.title = item.fileName || '';
    title.addEventListener('click', () => openLightbox(item.id));
    main.appendChild(title);
    hit.appendChild(main);
    body.appendChild(hit);
    row.appendChild(body);

    if (item.content) {
      row.appendChild(buildCaptionRow(item.content));
    }
  }

  const foot = document.createElement('div');
  foot.className = 'row-foot';

  const meta = document.createElement('span');
  meta.className = 'row-meta';
  meta.appendChild(buildMetaLine(item, [formatBytes(item.fileSize)]));
  attachDetailToggle(row, meta, item);
  foot.appendChild(meta);

  const actions = document.createElement('span');
  actions.className = 'row-actions';

  const copyImg = document.createElement('button');
  copyImg.type = 'button';
  copyImg.className = 'act-icon primary';
  copyImg.innerHTML = ICONS.copy;
  if (hasTodoNote) {
    copyImg.dataset.action = 'copy';
    copyImg.title = t('copyText');
    copyImg.setAttribute('aria-label', t('copyText'));
    copyImg.addEventListener('click', () => copyTextSilent(item.content, copyImg));
  } else {
    copyImg.title = t('copyImage');
    copyImg.setAttribute('aria-label', t('copyImage'));
    copyImg.addEventListener('click', () => copyImageSilent(item.id, copyImg));
  }
  actions.appendChild(copyImg);

  const dl = document.createElement('a');
  dl.className = 'act-icon';
  dl.href = fileUrl(item.id, true);
  dl.download = item.fileName || 'image';
  dl.innerHTML = ICONS.download;
  dl.title = t('downloadImage');
  dl.setAttribute('aria-label', t('downloadImage'));
  actions.appendChild(dl);

  actions.appendChild(makePinBtn(item));
  actions.appendChild(makeShareBtn(item.id));
  actions.appendChild(makeDeleteBtn(item.id));
  foot.appendChild(actions);
  row.appendChild(foot);
  return row;
}

function buildGalleryNode(item) {
  const atts = getAttachments(item);
  const first = atts[0] || null;
  const multi = atts.length > 1;

  const card = document.createElement('article');
  card.className = itemClassNames(item, 'gallery-item');
  card.dataset.id = String(item.id);

  const thumb = document.createElement('div');
  thumb.className = 'gallery-thumb';
  const img = document.createElement('img');
  img.src = multi ? attachmentUrl(item.id, first) : fileUrl(item.id);
  img.alt = (first && first.fileName) || item.fileName || t('image');
  img.loading = 'lazy';
  thumb.addEventListener('click', () => openLightbox(item.id, first ? first.id || 0 : 0));
  thumb.appendChild(img);
  if (multi) {
    const count = document.createElement('span');
    count.className = 'gallery-count';
    count.textContent = String(atts.length);
    thumb.appendChild(count);
  }
  card.appendChild(thumb);

  const foot = document.createElement('div');
  foot.className = 'gallery-foot';

  const meta = document.createElement('span');
  meta.className = 'gallery-meta';
  const totalSize = atts.reduce((sum, att) => sum + (att.fileSize || 0), 0);
  meta.appendChild(buildMetaLine(
    item,
    multi
      ? [t('typeImagesCount', { n: atts.length }), formatBytes(totalSize)]
      : [formatBytes(item.fileSize)]
  ));
  meta.title = multi
    ? atts.map((att) => att.fileName || '').filter(Boolean).join('\n')
    : (item.fileName || '');
  foot.appendChild(meta);

  const acts = document.createElement('span');
  acts.className = 'row-actions';

  const copyImg = document.createElement('button');
  copyImg.type = 'button';
  copyImg.className = 'act-icon primary';
  copyImg.innerHTML = ICONS.copy;
  const hasTodoNote = Boolean(item.isTodo && item.content && item.content.trim());
  if (hasTodoNote) {
    copyImg.dataset.action = 'copy';
    copyImg.title = t('copyText');
    copyImg.setAttribute('aria-label', t('copyText'));
    copyImg.addEventListener('click', () => copyTextSilent(item.content, copyImg));
  } else {
    copyImg.title = t('copyImage');
    copyImg.setAttribute('aria-label', t('copyImage'));
    copyImg.addEventListener('click', () => copyImageSilent(item.id, copyImg, multi ? first : null));
  }
  acts.appendChild(copyImg);

  if (multi) {
    acts.appendChild(makeMultiDownloadBtn(foot, item, atts));
  } else {
    const dl = document.createElement('a');
    dl.className = 'act-icon';
    dl.href = fileUrl(item.id, true);
    dl.download = item.fileName || 'image';
    dl.innerHTML = ICONS.download;
    dl.title = t('downloadImage');
    dl.setAttribute('aria-label', t('downloadImage'));
    acts.appendChild(dl);
  }

  acts.appendChild(makePinBtn(item));
  acts.appendChild(makeShareBtn(item.id));
  acts.appendChild(makeDeleteBtn(item.id));
  foot.appendChild(acts);
  card.appendChild(foot);
  return card;
}

function makePinBtn(item) {
  const btn = document.createElement('button');
  btn.type = 'button';
  btn.className = item.pinned ? 'act-icon pinned' : 'act-icon';
  btn.innerHTML = item.pinned ? ICONS.pinFilled : ICONS.pinOutline;
  btn.title = t(item.pinned ? 'unpin' : 'pin');
  btn.setAttribute('aria-label', btn.title);
  btn.addEventListener('click', () => handleTogglePin(item.id, !item.pinned, btn));
  return btn;
}

function makeShareBtn(id) {
  const btn = document.createElement('button');
  btn.type = 'button';
  btn.className = 'act-icon';
  btn.innerHTML = ICONS.share;
  btn.title = t('createShare10m');
  btn.setAttribute('aria-label', t('share'));
  btn.addEventListener('click', () => handleShareClick(id, btn));
  return btn;
}

function makeDeleteBtn(id) {
  const btn = document.createElement('button');
  btn.type = 'button';
  btn.className = 'act-icon danger';
  btn.innerHTML = ICONS.trash;
  btn.title = t('delete');
  btn.setAttribute('aria-label', t('delete'));
  btn.addEventListener('click', () => handleDeleteClick(id, btn));
  return btn;
}

/* ---------- Pin / Todo / Inline Edit / Share ---------- */
async function handleToggleTodo(id, completed, btn) {
  btn.disabled = true;
  try {
    const updated = await apiFetch(`/api/messages/${id}`, {
      method: 'PATCH',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ completed }),
    });
    updateItemIncrementally(updated);
  } catch (err) {
    showNotice(err.message);
    btn.disabled = false;
  }
}

async function handleSetTodo(id, isTodo, btn, contentOverride) {
  btn.disabled = true;
  const payload = { isTodo, completed: false };
  if (typeof contentOverride === 'string') {
    payload.content = contentOverride;
  }
  try {
    const updated = await apiFetch(`/api/messages/${id}`, {
      method: 'PATCH',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(payload),
    });
    if (state.editingId === id) {
      state.editingId = null;
      state.activeEditCancel = null;
    }
    updateItemIncrementally(updated);
  } catch (err) {
    showNotice(err.message);
    btn.disabled = false;
  }
}

async function handleClearCompletedTodos() {
  const btn = $('todo-clear-btn');
  if (!state.clearDoneConfirm) {
    state.clearDoneConfirm = true;
    btn.textContent = t('confirmClear');
    btn.classList.add('confirm-delete');
    clearTimeout(state.clearDoneTimer);
    state.clearDoneTimer = setTimeout(() => {
      state.clearDoneConfirm = false;
      btn.classList.remove('confirm-delete');
      syncTodoClearBar();
    }, 3000);
    return;
  }

  clearTimeout(state.clearDoneTimer);
  state.clearDoneConfirm = false;
  btn.classList.remove('confirm-delete');
  btn.disabled = true;
  try {
    const data = await apiFetch('/api/messages/todos/completed', { method: 'DELETE' });
    for (const id of data.ids || []) {
      removeItemIncrementally(id, true);
    }
    refreshStatsQuietly();
  } catch (err) {
    showNotice(err.message);
  } finally {
    btn.disabled = false;
    syncTodoClearBar();
  }
}

async function handleTogglePin(id, pinned, btn) {
  btn.disabled = true;
  try {
    const updated = await apiFetch(`/api/messages/${id}`, {
      method: 'PATCH',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ pinned }),
    });
    updateItemIncrementally(updated);
  } catch (err) {
    showNotice(err.message);
    btn.disabled = false;
  }
}

function startInlineEdit(item, row, contentEl, footEl) {
  if (
    state.editingId &&
    state.editingId !== item.id &&
    typeof state.activeEditCancel === 'function'
  ) {
    state.activeEditCancel();
  }
  state.editingId = item.id;

  const wrap = document.createElement('div');
  wrap.className = 'inline-edit-wrap';

  const ta = document.createElement('textarea');
  ta.className = 'inline-edit-input';
  ta.value = item.content;

  const bar = document.createElement('div');
  bar.className = 'inline-edit-bar';

  const left = document.createElement('span');
  left.className = 'inline-edit-left';

  const nextTodo = !item.isTodo;
  const convertBtn = document.createElement('button');
  convertBtn.type = 'button';
  convertBtn.className = nextTodo ? 'detail-action inline-convert-btn is-add' : 'detail-action inline-convert-btn is-remove';
  convertBtn.innerHTML = `${nextTodo ? ICONS.toTodo : ICONS.removeTodo}<span>${t(nextTodo ? 'convertToTodo' : 'removeFromTodo')}</span>`;
  left.appendChild(convertBtn);

  const hint = document.createElement('span');
  hint.className = 'inline-edit-hint';
  hint.textContent = t('editHint');
  left.appendChild(hint);
  bar.appendChild(left);

  const btns = document.createElement('span');
  btns.className = 'inline-edit-btns';

  const cancelBtn = document.createElement('button');
  cancelBtn.type = 'button';
  cancelBtn.className = 'text-btn';
  cancelBtn.textContent = t('cancel');

  const saveBtn = document.createElement('button');
  saveBtn.type = 'button';
  saveBtn.className = 'btn-primary inline-save-btn';
  saveBtn.textContent = t('save');

  btns.appendChild(cancelBtn);
  btns.appendChild(saveBtn);
  bar.appendChild(btns);
  wrap.appendChild(ta);
  wrap.appendChild(bar);

  const nextEl = contentEl.nextElementSibling;
  const expandEl =
    nextEl && nextEl.classList.contains('text-expand-btn')
      ? nextEl
      : contentEl.querySelector('.text-expand-btn');
  if (expandEl) expandEl.classList.add('hidden');
  contentEl.classList.add('hidden');
  footEl.classList.add('hidden');
  row.insertBefore(wrap, contentEl);

  convertBtn.addEventListener('click', () => {
    const nextText = ta.value;
    if (!nextText.trim()) {
      showNotice(t('contentEmpty'));
      ta.focus();
      return;
    }
    const contentOverride = nextText !== item.content ? nextText : undefined;
    handleSetTodo(item.id, nextTodo, convertBtn, contentOverride);
  });

  const cancel = () => {
    state.editingId = null;
    state.activeEditCancel = null;
    wrap.remove();
    contentEl.classList.remove('hidden');
    footEl.classList.remove('hidden');
    if (expandEl) expandEl.classList.remove('hidden');
    const latest = state.items.find((m) => m.id === item.id);
    if (latest && itemSignature(latest) !== itemSignature(item)) {
      const nextNode = buildItemNode(latest, state.filterType === 'image');
      const currentNode = state.itemNodes.get(item.id) || row;
      currentNode.replaceWith(nextNode);
      state.itemNodes.set(item.id, nextNode);
    }
  };
  state.activeEditCancel = cancel;

  const save = async () => {
    const nextText = ta.value;
    if (!nextText.trim()) {
      showNotice(t('contentEmpty'));
      ta.focus();
      return;
    }
    if (nextText === item.content) {
      cancel();
      return;
    }
    saveBtn.disabled = true;
    try {
      const updated = await apiFetch(`/api/messages/${item.id}`, {
        method: 'PATCH',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ content: nextText }),
      });
      if (state.editingId === item.id) {
        state.editingId = null;
        state.activeEditCancel = null;
      }
      updateItemIncrementally(updated);
    } catch (err) {
      showNotice(err.message);
      saveBtn.disabled = false;
    }
  };

  cancelBtn.addEventListener('click', cancel);
  saveBtn.addEventListener('click', save);
  ta.addEventListener('keydown', (e) => {
    if (e.key === 'Escape') {
      e.preventDefault();
      cancel();
    } else if (e.key === 'Enter' && (e.ctrlKey || e.metaKey)) {
      e.preventDefault();
      save();
    }
  });

  ta.style.height = 'auto';
  ta.style.height = `${Math.min(Math.max(ta.scrollHeight, 68), 260)}px`;
  ta.focus();
  ta.setSelectionRange(ta.value.length, ta.value.length);
}

const buttonDoneState = new WeakMap();

function flashButtonDone(btn, durationMs = 1400, doneTitle = null) {
  if (!btn) return;
  let saved = buttonDoneState.get(btn);
  if (saved) {
    clearTimeout(saved.timer);
  } else {
    saved = { html: btn.innerHTML, title: btn.title, timer: null };
    buttonDoneState.set(btn, saved);
  }
  btn.innerHTML = ICONS.check;
  btn.classList.add('done');
  if (doneTitle !== null) btn.title = doneTitle;
  saved.timer = setTimeout(() => {
    buttonDoneState.delete(btn);
    btn.innerHTML = saved.html;
    btn.classList.remove('done');
    if (doneTitle !== null) btn.title = saved.title;
  }, durationMs);
}

async function handleShareClick(id, btn) {
  btn.disabled = true;
  try {
    const data = await apiFetch(`/api/messages/${id}/share`, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ ttlMinutes: 10 }),
    });
    const shareURL = `${location.origin}${data.url}`;
    await writeClipboardText(shareURL);
    flashButtonDone(btn, 2000, t('copied'));
  } catch (err) {
    showNotice(localizeError(err.message) || t('createShareFailed'));
  } finally {
    btn.disabled = false;
  }
}

/* ---------- Silent Copy & Clipboard Paste-Send ---------- */
async function writeClipboardText(text) {
  if (navigator.clipboard && window.isSecureContext) {
    await navigator.clipboard.writeText(text);
    return;
  }
  const ta = document.createElement('textarea');
  ta.value = text;
  ta.style.position = 'fixed';
  ta.style.opacity = '0';
  document.body.appendChild(ta);
  ta.select();
  document.execCommand('copy');
  ta.remove();
}

async function copyTextSilent(text, btn) {
  try {
    await writeClipboardText(text);
    flashButtonDone(btn, 1400);
  } catch {
    showNotice(t('copyFailed'));
  }
}

async function copyFileSilent(item, btn, att = null) {
  const fileName = (att && att.fileName) || item.fileName || '';
  if (!isTextReadableFile(item, att)) {
    await copyTextSilent(fileName, btn);
    return;
  }
  btn.disabled = true;
  try {
    const res = await fetch(attachmentUrl(item.id, att), { credentials: 'same-origin' });
    if (res.status === 401) {
      handleAuthLost();
      return;
    }
    if (res.status === 409) {
      handleSpaceChanged();
      return;
    }
    if (!res.ok) throw new Error(t('copyFailed'));
    const text = await res.text();
    await writeClipboardText(text);
    flashButtonDone(btn, 1400);
  } catch {
    showNotice(t('copyFailed'));
  } finally {
    btn.disabled = false;
  }
}

async function copyImageSilent(id, btn, att = null) {
  if (!navigator.clipboard || !window.ClipboardItem || !window.isSecureContext) {
    showNotice(t('copyImageUnsupported'));
    return;
  }
  btn.disabled = true;
  try {
    const res = await fetch(attachmentUrl(id, att), { credentials: 'same-origin' });
    if (res.status === 401) {
      handleAuthLost();
      return;
    }
    if (res.status === 409) {
      handleSpaceChanged();
      return;
    }
    if (!res.ok) throw new Error(t('copyFailed'));
    const blob = await res.blob();
    const pngBlob = blob.type === 'image/png' ? blob : await convertBlobToPNG(blob);
    await navigator.clipboard.write([new ClipboardItem({ 'image/png': pngBlob })]);
    flashButtonDone(btn, 1400);
  } catch {
    showNotice(t('copyImageFailed'));
  } finally {
    btn.disabled = false;
  }
}

function convertBlobToPNG(blob) {
  return new Promise((resolve, reject) => {
    const url = URL.createObjectURL(blob);
    const img = new Image();
    img.onload = () => {
      URL.revokeObjectURL(url);
      const canvas = document.createElement('canvas');
      canvas.width = img.naturalWidth;
      canvas.height = img.naturalHeight;
      canvas.getContext('2d').drawImage(img, 0, 0);
      canvas.toBlob((out) => (out ? resolve(out) : reject(new Error('png encode failed'))), 'image/png');
    };
    img.onerror = () => { URL.revokeObjectURL(url); reject(new Error('image decode failed')); };
    img.src = url;
  });
}

async function handlePasteAndSend() {
  if (state.uploadingQueue || state.sendingText) return;
  if (!navigator.clipboard || !window.isSecureContext) {
    $('msg-input').focus();
    showNotice(t('pasteDirect'));
    return;
  }
  let files = [];
  let textContent = '';
  try {
    if (navigator.clipboard.read) {
      const clipItems = await navigator.clipboard.read();
      for (const ci of clipItems) {
        const imgType = ci.types.find((t) => t.startsWith('image/'));
        if (imgType) {
          const blob = await ci.getType(imgType);
          const ext = imgType.split('/')[1] || 'png';
          const stamp = new Date().toISOString().replace(/[:.]/g, '-').slice(0, 19);
          files.push(new File([blob], `clip-${stamp}.${ext}`, { type: imgType }));
        } else if (ci.types.includes('text/plain') && !textContent) {
          const blob = await ci.getType('text/plain');
          textContent = await blob.text();
        }
      }
    } else {
      textContent = await navigator.clipboard.readText();
    }
  } catch {
    $('msg-input').focus();
    showNotice(t('clipboardDenied'));
    return;
  }

  if (files.length > 0) {
    addPendingFiles(files);
    if (textContent.trim() && !$('msg-input').value.trim()) {
      $('msg-input').value = textContent.trim();
      saveDraft($('msg-input').value);
      autoResizeInput();
    }
    $('msg-input').focus();
    return;
  }
  if (!textContent.trim()) {
    showNotice(t('clipboardEmpty'));
    return;
  }
  if (state.uploadingQueue || state.sendingText) return;
  state.sendingText = true;
  syncSendButton();
  try {
    await sendTextMessage(textContent, false);
  } catch (err) {
    if (err && err.message) showNotice(localizeError(err.message));
  } finally {
    state.sendingText = false;
    syncSendButton();
  }
}

/* ---------- Delete (2-click inline confirm) ---------- */
async function handleDeleteClick(id, btn) {
  if (state.deleteConfirmId !== id) {
    resetDeleteConfirm();
    state.deleteConfirmId = id;
    btn.textContent = t('confirm');
    btn.classList.add('confirm-delete');
    state.deleteConfirmTimer = setTimeout(() => {
      if (state.deleteConfirmId === id) {
        state.deleteConfirmId = null;
        btn.innerHTML = ICONS.trash;
        btn.classList.remove('confirm-delete');
      }
    }, 3000);
    return;
  }

  resetDeleteConfirm();
  btn.disabled = true;
  try {
    await apiFetch(`/api/messages/${id}`, { method: 'DELETE' });
    removeItemIncrementally(id);
  } catch (err) {
    showNotice(err.message);
    btn.disabled = false;
  }
}

function resetDeleteConfirm() {
  clearTimeout(state.deleteConfirmTimer);
  state.deleteConfirmId = null;
  document.querySelectorAll('.act-icon.confirm-delete').forEach((el) => {
    el.innerHTML = ICONS.trash;
    el.classList.remove('confirm-delete');
  });
}

/* ---------- Sending & Sequential File Queue ---------- */
function syncSendButton() {
  const hasText = $('msg-input').value.trim().length > 0;
  const hasPending = state.pendingFiles.length > 0;
  const disabled = (!hasText && !hasPending) || state.uploadingQueue || state.sendingText;
  $('send-btn').disabled = disabled;
  $('send-todo-btn').disabled = disabled;
}

function autoResizeInput() {
  const ta = $('msg-input');
  ta.style.height = 'auto';
  ta.style.height = `${Math.min(Math.max(ta.scrollHeight, 86), 280)}px`;
  syncSendButton();
}

function newRequestKey() {
  if (typeof crypto !== 'undefined' && typeof crypto.randomUUID === 'function') {
    return crypto.randomUUID();
  }
  return `${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 12)}`;
}

function clearPendingSendKey() {
  state.pendingSendKey = '';
  state.pendingSendIntent = '';
}

async function sendTextMessage(text, asTodo = false) {
  const payload = asTodo ? { content: text, isTodo: true } : { content: text };
  const item = await apiFetch('/api/messages/text', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json', 'X-Idempotency-Key': newRequestKey() },
    body: JSON.stringify(payload),
  });
  insertItemIncrementally(item);
}

async function handleSend(asTodo = false) {
  if (state.uploadingQueue || state.sendingText) return;
  const ta = $('msg-input');
  const text = ta.value;

  if (state.pendingFiles.length > 0) {
    const staged = state.pendingFiles.slice();
    const files = staged.map((x) => x.file);
    const intent = asTodo ? 'todo' : 'normal';
    if (!state.pendingSendKey || state.pendingSendIntent !== intent) {
      state.pendingSendKey = newRequestKey();
      state.pendingSendIntent = intent;
    }
    const requestKey = state.pendingSendKey;
    const ok = await uploadFilesSequentially(files, text.trim(), asTodo, requestKey);
    if (!ok) return;
    removePendingEntries(staged);
    if (ta.value === text) {
      ta.value = '';
      saveDraft('');
      autoResizeInput();
    }
    clearPendingSendKey();
    return;
  }

  if (!text.trim()) return;
  state.sendingText = true;
  syncSendButton();
  const authGen = state.authGeneration;
  try {
    await sendTextMessage(text, asTodo);
    if (state.authGeneration === authGen && ta.value === text) {
      ta.value = '';
      saveDraft('');
      autoResizeInput();
    }
  } catch (err) {
    showNotice(err.message);
  } finally {
    state.sendingText = false;
    syncSendButton();
  }
}

async function uploadFilesSequentially(files, caption = '', asTodo = false, idempotencyKey = '') {
  if (!files || files.length === 0) return false;
  const gen = state.authGeneration;
  const maxFileMB = Math.max(0, Number(state.config.maxUploadMB) || 0);
  const maxBytes = maxUploadBytes();
  const batchMB = effectiveMaxBatchMB();
  const batchBytes = maxBatchBytes();

  if (files.length > MAX_BATCH_FILES) {
    showNotice(t('tooManyFiles'));
    return false;
  }
  for (const f of files) {
    if (maxBytes > 0 && f.size > maxBytes) {
      showNotice(t('fileTooLarge', { name: f.name || t('untitledFile'), max: maxFileMB }));
      return false;
    }
  }
  if (batchBytes > 0) {
    const totalBytes = files.reduce((sum, f) => sum + (f.size || 0), 0);
    if (totalBytes > batchBytes) {
      showNotice(t('batchTooLarge', { max: batchMB }));
      return false;
    }
  }

  state.uploadingQueue = true;
  state.uploadQueueAborted = false;
  syncSendButton();
  $('upload-bar').classList.remove('hidden');
  $('upload-name').textContent = files.length > 1
    ? `${files.length} × ${files[0].name || t('untitledFile')}`
    : (files[0].name || t('untitledFile'));
  $('upload-pct').textContent = '0%';
  $('upload-fill').style.width = '0%';

  try {
    return await uploadGroupedFiles(files, caption, asTodo, idempotencyKey || newRequestKey());
  } finally {
    if (gen === state.authGeneration) {
      state.uploadingQueue = false;
      state.activeUploadXHR = null;
      $('upload-bar').classList.add('hidden');
      $('upload-pct').textContent = '0%';
      $('upload-fill').style.width = '0%';
      autoResizeInput();
      syncSendButton();
    }
  }
}

function uploadGroupedFiles(files, caption, asTodo = false, requestKey) {
  return new Promise((resolve) => {
    const gen = state.authGeneration;
    const form = new FormData();
    form.append('group', '1');
    if (caption) form.append('content', caption);
    if (asTodo) form.append('isTodo', '1');
    for (const file of files) {
      form.append('file', file, file.name || 'file');
    }
    const fileLabel = files.length > 1
      ? `${files[0].name || t('untitledFile')} +${files.length - 1}`
      : (files[0].name || t('untitledFile'));

    const xhr = new XMLHttpRequest();
    state.activeUploadXHR = xhr;
    xhr.open('POST', '/api/messages/upload');
    xhr.withCredentials = true;
    xhr.setRequestHeader('X-Idempotency-Key', requestKey);
    if (state.multiSpace && state.spaceId) {
      xhr.setRequestHeader('X-Tooko-Space', state.spaceId);
    }

    xhr.upload.onprogress = (e) => {
      if (gen !== state.authGeneration || !e.lengthComputable) return;
      const pct = Math.min(100, Math.round((e.loaded / e.total) * 100));
      $('upload-pct').textContent = `${pct}%`;
      $('upload-fill').style.width = `${pct}%`;
    };

    xhr.onload = () => {
      state.activeUploadXHR = null;
      let data = {};
      try { data = JSON.parse(xhr.responseText); } catch {}
      if (gen !== state.authGeneration) {
        resolve(false);
        return;
      }
      if (xhr.status === 401) {
        state.uploadQueueAborted = true;
        handleAuthLost();
        resolve(false);
        return;
      }
      if (xhr.status === 409) {
        state.uploadQueueAborted = true;
        handleSpaceChanged();
        showNotice(t('spaceChanged'));
        resolve(false);
        return;
      }
      if (xhr.status >= 200 && xhr.status < 300) {
        for (const item of data.messages || []) insertItemIncrementally(item);
        resolve(true);
      } else {
        const codeMessage =
          data.code === 'too_many_files'
            ? t('tooManyFiles')
            : data.code === 'batch_too_large'
              ? t('batchTooLarge', { max: effectiveMaxBatchMB() })
              : '';
        showNotice(
          codeMessage ||
            localizeError(data.error) ||
            t('uploadFailed', { name: fileLabel, status: xhr.status })
        );
        resolve(false);
      }
    };

    xhr.onerror = () => {
      state.activeUploadXHR = null;
      if (gen !== state.authGeneration) {
        resolve(false);
        return;
      }
      showNotice(t('uploadNetworkError', { name: fileLabel }));
      resolve(false);
    };

    xhr.onabort = () => {
      state.activeUploadXHR = null;
      resolve(false);
    };

    xhr.send(form);
  });
}

/* ---------- Pending Paste ---------- */
function isSameFile(a, b) {
  return Boolean(a && b) &&
    a.name === b.name &&
    a.size === b.size &&
    a.lastModified === b.lastModified &&
    a.type === b.type;
}

function addPendingFiles(files) {
  let changed = false;
  for (const f of files || []) {
    if (state.pendingFiles.some((x) => isSameFile(x.file, f))) continue;
    state.pendingFiles.push({
      file: f,
      previewUrl: f.type && f.type.startsWith('image/') ? URL.createObjectURL(f) : '',
    });
    changed = true;
  }
  if (changed) clearPendingSendKey();
  renderPendingBar();
  syncSendButton();
}

function removePendingEntries(entries) {
  const removeSet = new Set(entries || []);
  if (removeSet.size === 0) return;
  for (const item of state.pendingFiles) {
    if (removeSet.has(item) && item.previewUrl) URL.revokeObjectURL(item.previewUrl);
  }
  state.pendingFiles = state.pendingFiles.filter((item) => !removeSet.has(item));
  renderPendingBar();
  syncSendButton();
}

function clearPendingFiles() {
  for (const item of state.pendingFiles) {
    if (item.previewUrl) URL.revokeObjectURL(item.previewUrl);
  }
  state.pendingFiles = [];
  clearPendingSendKey();
  renderPendingBar();
}

function renderPendingBar() {
  const bar = $('pending-bar');
  bar.innerHTML = '';
  if (state.pendingFiles.length === 0) {
    bar.classList.add('hidden');
    return;
  }
  bar.classList.remove('hidden');

  state.pendingFiles.forEach((item, idx) => {
    const chip = document.createElement('div');
    chip.className = 'pending-chip';

    if (item.previewUrl) {
      const img = document.createElement('img');
      img.className = 'pending-thumb';
      img.src = item.previewUrl;
      chip.appendChild(img);
    } else {
      const ext = document.createElement('span');
      ext.className = 'pending-ext';
      ext.textContent = fileExtLabel(item.file.name);
      chip.appendChild(ext);
    }

    const metaWrap = document.createElement('span');
    metaWrap.className = 'pending-chip-meta';

    const name = document.createElement('span');
    name.className = 'pending-chip-name';
    name.textContent = item.file.name || t('image');
    metaWrap.appendChild(name);

    const sz = document.createElement('span');
    sz.className = 'pending-chip-size';
    sz.textContent = formatBytes(item.file.size);
    metaWrap.appendChild(sz);

    chip.appendChild(metaWrap);

    const rm = document.createElement('button');
    rm.type = 'button';
    rm.className = 'pending-remove';
    rm.innerHTML = '&times;';
    rm.addEventListener('click', () => {
      if (item.previewUrl) URL.revokeObjectURL(item.previewUrl);
      state.pendingFiles.splice(idx, 1);
      clearPendingSendKey();
      renderPendingBar();
      syncSendButton();
    });
    chip.appendChild(rm);
    bar.appendChild(chip);
  });
}

/* ---------- Lightbox (Swipe + Double-Tap Zoom) ---------- */
function setLightboxZoom(zoomed) {
  state.lightboxZoomed = zoomed;
  $('lightbox-img').classList.toggle('zoomed', zoomed);
  const stage = document.querySelector('.lightbox-stage');
  if (stage) stage.classList.toggle('is-zoomed', zoomed);
}

function buildLightboxImages() {
  const imgs = [];
  for (const item of state.items) {
    for (const att of getAttachments(item)) {
      if (!isAttachmentImage(att)) continue;
      imgs.push({
        itemId: item.id,
        attId: att.id || 0,
        fileName: att.fileName || item.fileName || '',
        fileSize: att.fileSize || 0,
        url: attachmentUrl(item.id, att, false),
        downloadUrl: attachmentUrl(item.id, att, true),
      });
    }
  }
  return imgs;
}

function openLightbox(itemId, attId = 0) {
  const imgs = buildLightboxImages();
  const idx = attId > 0
    ? imgs.findIndex((slide) => slide.itemId === itemId && slide.attId === attId)
    : imgs.findIndex((slide) => slide.itemId === itemId);
  if (idx < 0) return;
  state.lightboxImages = imgs;
  state.lightboxIndex = idx;
  setLightboxZoom(false);
  renderLightbox();
  $('lightbox').classList.remove('hidden');
}

function closeLightbox() {
  setLightboxZoom(false);
  $('lightbox').classList.add('hidden');
  $('lightbox-img').src = '';
  state.lightboxIndex = -1;
}

function stepLightbox(delta) {
  if (state.lightboxImages.length <= 1) return;
  setLightboxZoom(false);
  state.lightboxIndex =
    (state.lightboxIndex + delta + state.lightboxImages.length) % state.lightboxImages.length;
  renderLightbox();
}

function renderLightbox() {
  const slide = state.lightboxImages[state.lightboxIndex];
  if (!slide) return;
  $('lightbox-img').src = slide.url;
  $('lightbox-info').textContent = `${slide.fileName || t('image')} · ${formatBytes(slide.fileSize)} (${state.lightboxIndex + 1}/${state.lightboxImages.length})`;
  const dl = $('lightbox-download');
  dl.href = slide.downloadUrl;
  dl.download = slide.fileName || 'image';
  const multi = state.lightboxImages.length > 1;
  $('lightbox-prev').classList.toggle('hidden', !multi);
  $('lightbox-next').classList.toggle('hidden', !multi);
}

/* ---------- Storage Popover ---------- */
function formatRetentionDays(days) {
  const n = Number(days) || 0;
  return n > 0 ? t('storageRuleDays', { days: n }) : t('permanent');
}

function formatInviteRemaining(expiresAt) {
  const ts = Number(expiresAt) || 0;
  if (!ts) return '';
  const diff = ts - Date.now();
  if (diff <= 0) return t('inviteExpired');
  const hours = Math.ceil(diff / 3600000);
  if (hours < 24) return t('inviteExpiresInHours', { n: hours });
  const days = Math.ceil(diff / 86400000);
  return t('inviteExpiresInDays', { n: days });
}

function storageRuleLabel(days) {
  return formatRetentionDays(days);
}

function retentionPresetOptions() {
  return [
    { value: 7, label: storageRuleLabel(7) },
    { value: 30, label: storageRuleLabel(30) },
    { value: 90, label: storageRuleLabel(90) },
    { value: 0, label: t('permanent') },
  ];
}

function resetStorageInlineState() {
  clearTimeout(state.storageDeleteConfirmTimer);
  clearTimeout(state.storagePurgeTimer);
  clearTimeout(state.storageSuspendConfirmTimer);
  clearTimeout(state.storageInviteFeedbackTimer);
  state.storageDeleteConfirmTimer = null;
  state.storagePurgeTimer = null;
  state.storageSuspendConfirmTimer = null;
  state.storageInviteFeedbackTimer = null;
  state.storageDeleteConfirmId = null;
  state.storagePurgeConfirm = false;
  state.storageSuspendConfirmSpace = null;
  state.storageInviteFeedback = '';
}

function syncStoragePopoverViewportCap() {
  const pop = $('storage-popover');
  if (!pop) return;
  if (!state.storageOpen) {
    pop.style.maxHeight = '';
    return;
  }
  const vv = window.visualViewport;
  if (!vv) {
    pop.style.maxHeight = '';
    return;
  }
  const top = Math.max(0, pop.getBoundingClientRect().top);
  const available = Math.max(0, Math.floor(vv.height - top - 12));
  pop.style.maxHeight = `${Math.min(540, available)}px`;
}

function closeStoragePopover() {
  state.storageOpen = false;
  state.storageSpacesOpen = false;
  state.storageInviteOpen = false;
  state.storageInvites = [];
  state.storageInviteLoaded = false;
  state.storageLastInviteUrl = '';
  state.storageLoadSeq += 1;
  resetStorageInlineState();
  const pop = $('storage-popover');
  if (pop) {
    pop.style.maxHeight = '';
    pop.classList.add('hidden');
    pop.innerHTML = '';
  }
  const btn = $('storage-text');
  if (btn) btn.setAttribute('aria-expanded', 'false');
}

function openStoragePopover() {
  if (!state.authenticated) return;
  state.storageOpen = true;
  state.storageSpacesOpen = false;
  state.storageInviteOpen = false;
  state.storageInvites = [];
  state.storageInviteLoaded = false;
  state.storageLastInviteUrl = '';
  resetStorageInlineState();
  const pop = $('storage-popover');
  if (!pop) return;
  pop.classList.remove('hidden');
  pop.setAttribute('aria-label', t('storageHeading'));
  $('storage-text').setAttribute('aria-expanded', 'true');
  renderStoragePopover();
  syncStoragePopoverViewportCap();
  refreshStoragePopover();
}

function toggleStoragePopover() {
  if (state.storageOpen) closeStoragePopover();
  else openStoragePopover();
}

async function refreshStoragePopover(silent = false) {
  if (!state.authenticated) return;
  const seq = ++state.storageLoadSeq;
  const gen = state.authGeneration;
  try {
    const jobs = [apiFetch('/api/storage')];
    jobs.push(
      state.isAdmin && state.multiSpace
        ? apiFetch('/api/admin/storage')
        : Promise.resolve(null)
    );
    const [summary, admin] = await Promise.all(jobs);
    if (seq !== state.storageLoadSeq || gen !== state.authGeneration) return;
    state.storageSummary = summary;
    state.adminStorage = state.isAdmin && state.multiSpace ? admin : null;
    if (summary && summary.isAdmin !== undefined) {
      state.isAdmin = Boolean(summary.isAdmin);
    }
    if (summary && summary.canInvite !== undefined) {
      state.canInvite = Boolean(summary.canInvite);
    }
    if (summary && typeof summary.totalBytes === 'number') {
      $('storage-value').textContent = formatBytes(summary.totalBytes);
    }
    if (state.storageOpen) renderStoragePopover();
  } catch (err) {
    if (seq !== state.storageLoadSeq || gen !== state.authGeneration) return;
    if (!silent) showNotice(localizeError(err.message));
  }
}

function storageEmptyEl(text) {
  const el = document.createElement('div');
  el.className = 'storage-empty';
  el.textContent = text;
  return el;
}

function buildStorageSegment(options, activeValue, onSelect, extraClass = '') {
  const group = document.createElement('span');
  group.className = 'share-ttl-group';
  if (extraClass) group.classList.add(extraClass);
  for (const opt of options) {
    const btn = document.createElement('button');
    btn.type = 'button';
    const active = Number(opt.value) === Number(activeValue);
    btn.className = active ? 'share-ttl-btn active' : 'share-ttl-btn';
    btn.textContent = opt.label;
    btn.setAttribute('aria-pressed', String(active));
    btn.addEventListener('click', () => onSelect(opt.value));
    group.appendChild(btn);
  }
  return group;
}

function buildOwnRetentionSection(section, effectiveDays) {
  const title = document.createElement('div');
  title.className = 'storage-section-title';
  const left = document.createElement('span');
  left.textContent = t('detailRetention');
  const right = document.createElement('span');
  right.textContent = storageRuleLabel(effectiveDays);
  title.appendChild(left);
  title.appendChild(right);
  section.appendChild(title);

  section.appendChild(
    buildStorageSegment(retentionPresetOptions(), effectiveDays, (days) => {
      handleOwnPolicyUpdate(days);
    })
  );

  const check = document.createElement('label');
  check.className = 'storage-check';
  const input = document.createElement('input');
  input.type = 'checkbox';
  input.checked = Boolean(state.storageApplyExisting);
  input.addEventListener('change', () => {
    state.storageApplyExisting = input.checked;
  });
  const text = document.createElement('span');
  text.textContent = t('storageApplyExisting');
  check.appendChild(input);
  check.appendChild(text);
  section.appendChild(check);
}

function storageInvitesVisible() {
  return Boolean(
    state.canInvite &&
      (state.storageInviteOpen ||
        (state.storageSpacesOpen && !(state.isAdmin && state.multiSpace)))
  );
}

function buildSpacesSection() {
  const section = document.createElement('div');
  section.className = 'storage-section storage-spaces-section';
  const canAdminSpaces = state.isAdmin && state.multiSpace;

  const head = document.createElement('div');
  head.className = 'storage-spaces-head';

  const disclosure = document.createElement('button');
  disclosure.type = 'button';
  disclosure.className = 'storage-spaces-toggle';
  disclosure.setAttribute('aria-expanded', String(state.storageSpacesOpen));
  const arrow = document.createElement('span');
  arrow.className = 'storage-spaces-arrow';
  arrow.textContent = state.storageSpacesOpen ? '▾' : '▸';
  const label = document.createElement('span');
  label.className = 'storage-spaces-label';
  label.textContent = t('storageSpaces');
  disclosure.appendChild(arrow);
  disclosure.appendChild(label);
  disclosure.addEventListener('click', () => {
    if (state.storageSpacesOpen) {
      state.storageSpacesOpen = false;
      state.storageInviteOpen = false;
    } else {
      state.storageSpacesOpen = true;
      if (state.canInvite && !canAdminSpaces && !state.storageInviteLoaded) {
        refreshStorageInvites();
      }
    }
    renderStoragePopover();
  });
  head.appendChild(disclosure);

  if (state.canInvite) {
    const inviteToggle = document.createElement('button');
    inviteToggle.type = 'button';
    inviteToggle.className = 'storage-link-btn accent';
    inviteToggle.textContent = state.storageInviteOpen
      ? t('cancel')
      : t('inviteToggleShow');
    inviteToggle.setAttribute('aria-expanded', String(state.storageInviteOpen));
    inviteToggle.addEventListener('click', () => {
      if (state.storageInviteOpen) {
        state.storageInviteOpen = false;
        renderStoragePopover();
        return;
      }
      state.storageSpacesOpen = true;
      state.storageInviteOpen = true;
      const needsLoad = !state.storageInviteLoaded;
      renderStoragePopover();
      if (needsLoad) refreshStorageInvites();
    });
    head.appendChild(inviteToggle);
  }
  section.appendChild(head);

  if (!state.storageSpacesOpen) return section;

  const body = document.createElement('div');
  body.className = 'storage-spaces-body';
  const admin = state.adminStorage || { spaces: [] };

  if (state.canInvite && state.storageInviteOpen) {
    body.appendChild(buildInviteForm());
  }

  if (storageInvitesVisible()) {
    const sub = document.createElement('div');
    sub.className = 'storage-subsection';
    const title = document.createElement('div');
    title.className = 'storage-subsection-title';
    title.textContent = t('inviteActive');
    sub.appendChild(title);
    sub.appendChild(buildInviteList());
    body.appendChild(sub);
  }

  const hasInviteBlock = (state.canInvite && state.storageInviteOpen) || storageInvitesVisible();

  if (canAdminSpaces) {
    const sub = document.createElement('div');
    sub.className = 'storage-subsection';
    if (hasInviteBlock) {
      const otherTitle = document.createElement('div');
      otherTitle.className = 'storage-subsection-title';
      const otherLabel = document.createElement('span');
      otherLabel.textContent = t('storageOtherSpaces');
      otherTitle.appendChild(otherLabel);
      sub.appendChild(otherTitle);
    }

    const currentSpace = state.spaceId || 'default';
    const spaces = Array.isArray(admin.spaces) ? admin.spaces : [];
    const others = spaces.filter((sp) => sp.spaceId !== currentSpace);
    const list = document.createElement('div');
    list.className = 'storage-space-list';
    if (others.length === 0) {
      list.appendChild(storageEmptyEl(t('storageNoOtherSpaces')));
    } else {
      for (const sp of others) {
        list.appendChild(buildAdminSpaceRow(sp));
      }
    }
    sub.appendChild(list);
    body.appendChild(sub);
  }

  section.appendChild(body);
  return section;
}

function buildInviteForm() {
  const form = document.createElement('div');
  form.className = 'storage-invite-card';

  const spaceInput = document.createElement('input');
  spaceInput.type = 'text';
  spaceInput.className = 'storage-note-input storage-invite-input';
  spaceInput.maxLength = 32;
  spaceInput.autocomplete = 'off';
  spaceInput.autocapitalize = 'none';
  spaceInput.spellcheck = false;
  spaceInput.placeholder = t('inviteSuggestedSpace');
  spaceInput.value = state.storageInviteDraft.suggestedSpaceId || '';
  spaceInput.addEventListener('input', () => {
    state.storageInviteDraft.suggestedSpaceId = spaceInput.value;
  });
  form.appendChild(spaceInput);

  const retentionField = document.createElement('div');
  retentionField.className = 'storage-invite-field';
  const retentionLabel = document.createElement('span');
  retentionLabel.className = 'storage-field-label';
  retentionLabel.textContent = t('inviteRetentionLabel');
  retentionField.appendChild(retentionLabel);
  retentionField.appendChild(
    buildStorageSegment(
      retentionPresetOptions(),
      state.storageInviteDraft.fileRetentionDays,
      (days) => {
        state.storageInviteDraft.fileRetentionDays = days;
        renderStoragePopover();
      }
    )
  );
  form.appendChild(retentionField);

  const ttlField = document.createElement('div');
  ttlField.className = 'storage-invite-field';
  const ttlLabel = document.createElement('span');
  ttlLabel.className = 'storage-field-label';
  ttlLabel.textContent = t('inviteTtlLabel');
  ttlField.appendChild(ttlLabel);
  ttlField.appendChild(
    buildStorageSegment(
      [
        { value: 1, label: t('inviteTtl1h') },
        { value: 24, label: t('inviteTtl24h') },
        { value: 168, label: t('inviteTtl7d') },
      ],
      state.storageInviteDraft.ttlHours,
      (hours) => {
        state.storageInviteDraft.ttlHours = hours;
        renderStoragePopover();
      },
      'storage-invite-ttl'
    )
  );
  form.appendChild(ttlField);

  const createBtn = document.createElement('button');
  createBtn.type = 'button';
  createBtn.className = 'btn-primary storage-submit storage-invite-create';
  if (state.storageInviteFeedback === 'copied') {
    createBtn.innerHTML = `${ICONS.check}<span>${t('inviteLinkCopied')}</span>`;
  } else {
    createBtn.textContent = t('inviteCreate');
  }
  createBtn.addEventListener('click', () => handleCreateInvite(createBtn));
  form.appendChild(createBtn);

  if (state.storageLastInviteUrl) {
    const urlRow = document.createElement('div');
    urlRow.className = 'storage-invite-url-row';
    const urlText = document.createElement('span');
    urlText.className = 'storage-invite-url';
    urlText.textContent = state.storageLastInviteUrl;
    const copyBtn = document.createElement('button');
    copyBtn.type = 'button';
    copyBtn.className = 'storage-link-btn accent';
    copyBtn.textContent = t('copy');
    copyBtn.addEventListener('click', () => copyTextSilent(state.storageLastInviteUrl, copyBtn));
    urlRow.appendChild(urlText);
    urlRow.appendChild(copyBtn);
    form.appendChild(urlRow);
  }

  return form;
}

function buildInviteList() {
  const wrap = document.createElement('div');
  wrap.className = 'storage-invite-list';

  if (!state.storageInviteLoaded) {
    wrap.appendChild(storageEmptyEl(t('inviteLoading')));
    return wrap;
  }

  const invites = Array.isArray(state.storageInvites) ? state.storageInvites : [];
  if (invites.length === 0) {
    wrap.appendChild(storageEmptyEl(t('inviteNone')));
    return wrap;
  }
  for (const inv of invites) {
    const row = document.createElement('div');
    row.className = 'storage-invite-item';
    const summary = document.createElement('span');
    summary.className = 'storage-invite-summary';
    summary.textContent = `${inv.suggestedSpaceId || t('inviteAnySpace')} · ${formatRetentionDays(inv.fileRetentionDays)} · ${formatInviteRemaining(inv.expiresAt)}`;
    const revoke = document.createElement('button');
    revoke.type = 'button';
    revoke.className = 'storage-link-btn';
    revoke.textContent = t('inviteRevoke');
    revoke.addEventListener('click', () => handleRevokeInvite(inv.id, revoke));
    row.appendChild(summary);
    row.appendChild(revoke);
    wrap.appendChild(row);
  }
  return wrap;
}

function buildAdminSpaceRow(sp) {
  const row = document.createElement('div');
  row.className = 'storage-space-item';

  const head = document.createElement('div');
  head.className = 'storage-space-head';
  const meta = document.createElement('span');
  meta.className = 'storage-space-meta';
  const name = document.createElement('span');
  name.className = 'storage-space-name';
  name.textContent = sp.spaceId;
  meta.appendChild(name);
  if (sp.disabled) {
    const tag = document.createElement('span');
    tag.className = 'storage-space-tag';
    tag.textContent = t('spaceSuspended');
    meta.appendChild(tag);
  }
  const used = document.createElement('span');
  used.className = 'storage-space-used';
  used.textContent = formatBytes(Number(sp.usedBytes) || 0);
  meta.appendChild(used);
  head.appendChild(meta);

  if (sp.source === 'dynamic') {
    const arming = state.storageSuspendConfirmSpace === sp.spaceId;
    const action = document.createElement('button');
    action.type = 'button';
    if (arming) {
      action.className = sp.disabled
        ? 'storage-link-btn accent'
        : 'storage-link-btn confirm-delete';
      action.textContent = t('confirm');
    } else if (sp.disabled) {
      action.className = 'storage-link-btn accent';
      action.textContent = t('spaceEnable');
    } else {
      action.className = 'storage-link-btn';
      action.textContent = t('spaceSuspend');
    }
    action.addEventListener('click', () => handleToggleSpaceDisabled(sp, action));
    head.appendChild(action);
  }

  row.appendChild(head);
  row.appendChild(
    buildStorageSegment(retentionPresetOptions(), sp.fileRetentionDays, (days) => {
      handleAdminPolicyUpdate(sp.spaceId, { fileRetentionDays: days, applyExisting: false });
    })
  );
  return row;
}

function buildStorageLargestItem(item) {
  const row = document.createElement('div');
  row.className = 'storage-largest-item';

  const name = document.createElement('span');
  name.className = 'storage-largest-name';
  const label = item.remark
    ? `${item.name || t('untitledFile')} · ${item.remark}`
    : item.name || t('untitledFile');
  name.textContent = label;
  name.title = label;
  row.appendChild(name);

  const stateTag = document.createElement('span');
  stateTag.className = 'storage-largest-state';
  stateTag.textContent = t(item.kept ? 'storageItemKept' : 'storageItemExpirable');
  row.appendChild(stateTag);

  const size = document.createElement('span');
  size.className = 'storage-largest-size';
  size.textContent = formatBytes(Number(item.fileSize) || 0);
  row.appendChild(size);

  const confirming = state.storageDeleteConfirmId === item.id;
  const del = document.createElement('button');
  del.type = 'button';
  del.className = confirming ? 'storage-largest-del confirm-delete' : 'storage-largest-del';
  del.textContent = confirming ? t('confirm') : '×';
  del.title = confirming ? t('confirm') : t('delete');
  del.setAttribute('aria-label', del.title);
  del.addEventListener('click', () => handleStorageItemDelete(item.id));
  row.appendChild(del);
  return row;
}

function captureStoragePopoverInputFocus(pop) {
  const active = document.activeElement;
  if (!active || active.tagName !== 'INPUT' || !pop.contains(active)) return null;
  const classes = Array.from(active.classList);
  let selector = '';
  if (active.id) {
    selector = `#${CSS.escape(active.id)}`;
  } else if (classes.length > 0) {
    selector = `.${classes.map((name) => CSS.escape(name)).join('.')}`;
  } else if (active.type) {
    selector = `input[type="${CSS.escape(active.type)}"]`;
  }
  if (!selector) return null;
  return {
    selector,
    selectionStart: typeof active.selectionStart === 'number' ? active.selectionStart : null,
    selectionEnd: typeof active.selectionEnd === 'number' ? active.selectionEnd : null,
  };
}

function restoreStoragePopoverInputFocus(pop, focusState) {
  if (!focusState) return;
  const input = pop.querySelector(focusState.selector);
  if (!input) return;
  input.focus({ preventScroll: true });
  if (focusState.selectionStart === null || typeof input.setSelectionRange !== 'function') return;
  try {
    input.setSelectionRange(
      focusState.selectionStart,
      focusState.selectionEnd === null ? focusState.selectionStart : focusState.selectionEnd
    );
  } catch {}
}

function renderStoragePopover() {
  const pop = $('storage-popover');
  if (!pop || !state.storageOpen) return;
  const focusState = captureStoragePopoverInputFocus(pop);
  const scrollTop = pop.scrollTop;
  const summary = state.storageSummary;
  pop.innerHTML = '';
  if (!summary) {
    pop.appendChild(storageEmptyEl('…'));
    pop.scrollTop = scrollTop;
    restoreStoragePopoverInputFocus(pop, focusState);
    return;
  }

  const policy = summary.policy || {};
  const effectiveDays = Number(policy.fileRetentionDays) || 0;
  const maxStorageMB = Number(policy.maxStorageMB) || 0;
  const totalBytes = Number(summary.totalBytes) || 0;
  const isAdmin = Boolean(summary.isAdmin !== undefined ? summary.isAdmin : state.isAdmin);

  const header = document.createElement('div');
  header.className = 'storage-popover-header';
  const title = document.createElement('span');
  title.className = 'storage-popover-title';
  title.textContent = t('storageHeading');
  header.appendChild(title);
  const total = document.createElement('span');
  total.className = 'storage-popover-total';
  total.textContent =
    maxStorageMB > 0
      ? t('storageQuotaOf', {
          used: formatBytes(totalBytes),
          quota: formatBytes(maxStorageMB * 1024 * 1024),
        })
      : formatBytes(totalBytes);
  header.appendChild(total);
  pop.appendChild(header);

  if (maxStorageMB > 0) {
    const quota = document.createElement('div');
    quota.className = 'storage-quota';
    const fill = document.createElement('div');
    fill.className = 'storage-quota-fill';
    const limitBytes = maxStorageMB * 1024 * 1024;
    const pct = Math.min(100, Math.max(0, (totalBytes / limitBytes) * 100));
    fill.style.width = `${pct}%`;
    quota.appendChild(fill);
    pop.appendChild(quota);
  }

  const breakdown = document.createElement('div');
  breakdown.className = 'storage-breakdown';
  const addStat = (label, bucket) => {
    const row = document.createElement('div');
    row.className = 'storage-stat';
    const l = document.createElement('span');
    l.className = 'storage-stat-label';
    l.textContent = label;
    const count = document.createElement('span');
    count.className = 'storage-stat-count';
    count.textContent = String(bucket?.count || 0);
    const size = document.createElement('span');
    size.className = 'storage-stat-size';
    size.textContent = formatBytes(bucket?.bytes || 0);
    row.appendChild(l);
    row.appendChild(count);
    row.appendChild(size);
    breakdown.appendChild(row);
  };
  addStat(t('storageImages'), summary.images);
  addStat(t('storageFiles'), summary.files);
  addStat(t('storageKept'), summary.kept);
  addStat(t('storageExpirable'), summary.expirable);
  pop.appendChild(breakdown);

  const retentionSection = document.createElement('div');
  retentionSection.className = 'storage-section';
  buildOwnRetentionSection(retentionSection, effectiveDays);
  pop.appendChild(retentionSection);

  const largestSection = document.createElement('div');
  largestSection.className = 'storage-section';
  const largestTitle = document.createElement('div');
  largestTitle.className = 'storage-section-title';
  const largestLabel = document.createElement('span');
  largestLabel.textContent = t('storageLargest');
  largestTitle.appendChild(largestLabel);
  largestSection.appendChild(largestTitle);
  const largest = Array.isArray(summary.largest) ? summary.largest : [];
  if (largest.length === 0) {
    largestSection.appendChild(storageEmptyEl(t('storageNoAttachments')));
  } else {
    for (const item of largest) largestSection.appendChild(buildStorageLargestItem(item));
  }

  const expirable = summary.expirable || { count: 0, bytes: 0 };
  if (Number(expirable.count) > 0) {
    const footer = document.createElement('div');
    footer.className = 'storage-footer';
    const purgeBtn = document.createElement('button');
    purgeBtn.type = 'button';
    purgeBtn.className = state.storagePurgeConfirm
      ? 'storage-link-btn danger confirm-delete'
      : 'storage-link-btn danger';
    purgeBtn.textContent = state.storagePurgeConfirm
      ? t('storageConfirmPurge')
      : t('storagePurgeBtn', { size: formatBytes(Number(expirable.bytes) || 0) });
    purgeBtn.addEventListener('click', handleStoragePurgeClick);
    footer.appendChild(purgeBtn);
    largestSection.appendChild(footer);
  }
  pop.appendChild(largestSection);

  if (state.canInvite || (isAdmin && state.multiSpace)) {
    pop.appendChild(buildSpacesSection());
  }
  pop.scrollTop = scrollTop;
  restoreStoragePopoverInputFocus(pop, focusState);
}

async function handleAdminPolicyUpdate(spaceId, payload) {
  try {
    const res = await apiFetch(`/api/admin/spaces/${encodeURIComponent(spaceId)}/policy`, {
      method: 'PATCH',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(payload),
    });
    if (payload.applyExisting) await syncIncremental();
    await revalidateSession();
    if (state.storageOpen) await refreshStoragePopover(true);
    else await refreshStatsQuietly();
    return res;
  } catch (err) {
    showNotice(localizeError(err.message));
    if (state.storageOpen) refreshStoragePopover(true);
    return null;
  }
}

async function handleOwnPolicyUpdate(days) {
  const applyExisting = Boolean(state.storageApplyExisting);
  try {
    const res = await apiFetch('/api/storage/policy', {
      method: 'PATCH',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({
        fileRetentionDays: days,
        applyExisting,
      }),
    });
    if (applyExisting) await syncIncremental();
    await revalidateSession();
    if (state.storageOpen) await refreshStoragePopover(true);
    else await refreshStatsQuietly();
    return res;
  } catch (err) {
    showNotice(localizeError(err.message));
    if (state.storageOpen) refreshStoragePopover(true);
    return null;
  }
}

function handleStorageItemDelete(id) {
  if (state.storageDeleteConfirmId !== id) {
    resetStorageInlineState();
    state.storageDeleteConfirmId = id;
    renderStoragePopover();
    state.storageDeleteConfirmTimer = setTimeout(() => {
      if (state.storageDeleteConfirmId === id) {
        state.storageDeleteConfirmId = null;
        state.storageDeleteConfirmTimer = null;
        if (state.storageOpen) renderStoragePopover();
      }
    }, 3000);
    return;
  }
  resetStorageInlineState();
  (async () => {
    try {
      await apiFetch(`/api/messages/${id}`, { method: 'DELETE' });
      removeItemIncrementally(id);
      await refreshStatsQuietly();
      await refreshStoragePopover(true);
    } catch (err) {
      showNotice(localizeError(err.message));
      await refreshStoragePopover(true);
    }
  })();
}

function handleStoragePurgeClick() {
  if (!state.storagePurgeConfirm) {
    resetStorageInlineState();
    state.storagePurgeConfirm = true;
    renderStoragePopover();
    state.storagePurgeTimer = setTimeout(() => {
      state.storagePurgeConfirm = false;
      state.storagePurgeTimer = null;
      if (state.storageOpen) renderStoragePopover();
    }, 3000);
    return;
  }
  resetStorageInlineState();
  (async () => {
    try {
      const data = await apiFetch('/api/storage/expirable', { method: 'DELETE' });
      for (const id of data.ids || []) removeItemIncrementally(id, true);
      await refreshStatsQuietly();
      await refreshStoragePopover(true);
    } catch (err) {
      showNotice(localizeError(err.message));
      await refreshStoragePopover(true);
    }
  })();
}

async function refreshStorageInvites(silent = false) {
  if (!state.authenticated || !state.canInvite) return;
  const seq = ++state.storageInviteSeq;
  const gen = state.authGeneration;
  try {
    const data = await apiFetch('/api/admin/invites');
    if (seq !== state.storageInviteSeq || gen !== state.authGeneration) return;
    state.storageInvites = Array.isArray(data.invites) ? data.invites : [];
    state.storageInviteLoaded = true;
    if (state.storageOpen && storageInvitesVisible()) renderStoragePopover();
  } catch (err) {
    if (seq !== state.storageInviteSeq || gen !== state.authGeneration) return;
    state.storageInviteLoaded = true;
    if (!silent) showNotice(localizeError(err.message));
    if (state.storageOpen && storageInvitesVisible()) renderStoragePopover();
  }
}

async function handleCreateInvite(btn) {
  if (!state.canInvite) return;
  if (btn) btn.disabled = true;
  const draft = state.storageInviteDraft;
  const payload = {
    fileRetentionDays: Number(draft.fileRetentionDays) || 0,
    ttlHours: Number(draft.ttlHours) || 24,
  };
  const suggested = String(draft.suggestedSpaceId || '').trim();
  if (suggested) payload.suggestedSpaceId = suggested;
  try {
    const data = await apiFetch('/api/admin/invites', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(payload),
    });
    const fullUrl = `${location.origin}${data.path || ''}`;
    state.storageLastInviteUrl = fullUrl;
    state.storageInviteDraft.suggestedSpaceId = '';
    let copied = false;
    try {
      await writeClipboardText(fullUrl);
      copied = true;
    } catch {
      showNotice(t('copyFailed'));
    }
    clearTimeout(state.storageInviteFeedbackTimer);
    state.storageInviteFeedback = copied ? 'copied' : '';
    state.storageInviteFeedbackTimer = null;
    if (copied) {
      state.storageInviteFeedbackTimer = setTimeout(() => {
        state.storageInviteFeedback = '';
        state.storageInviteFeedbackTimer = null;
        if (state.storageOpen) renderStoragePopover();
      }, 2000);
    }
    await refreshStorageInvites(true);
    if (state.storageOpen) renderStoragePopover();
  } catch (err) {
    showNotice(localizeError(err.message));
    if (btn && btn.isConnected) btn.disabled = false;
  }
}

async function handleRevokeInvite(id, btn) {
  if (btn) btn.disabled = true;
  try {
    await apiFetch(`/api/admin/invites/${id}`, { method: 'DELETE' });
    await refreshStorageInvites(true);
    if (state.storageOpen) renderStoragePopover();
  } catch (err) {
    showNotice(localizeError(err.message));
    if (btn && btn.isConnected) btn.disabled = false;
    await refreshStorageInvites(true);
  }
}

function handleToggleSpaceDisabled(sp, btn) {
  if (state.storageSuspendConfirmSpace !== sp.spaceId) {
    clearTimeout(state.storageSuspendConfirmTimer);
    state.storageSuspendConfirmSpace = sp.spaceId;
    renderStoragePopover();
    state.storageSuspendConfirmTimer = setTimeout(() => {
      if (state.storageSuspendConfirmSpace === sp.spaceId) {
        state.storageSuspendConfirmSpace = null;
        state.storageSuspendConfirmTimer = null;
        if (state.storageOpen) renderStoragePopover();
      }
    }, 3000);
    return;
  }
  clearTimeout(state.storageSuspendConfirmTimer);
  state.storageSuspendConfirmTimer = null;
  state.storageSuspendConfirmSpace = null;
  if (btn) btn.disabled = true;
  (async () => {
    try {
      await apiFetch(`/api/admin/spaces/${encodeURIComponent(sp.spaceId)}/status`, {
        method: 'PATCH',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ disabled: !sp.disabled }),
      });
      await refreshStoragePopover(true);
    } catch (err) {
      showNotice(localizeError(err.message));
      await refreshStoragePopover(true);
    }
  })();
}

/* ---------- Long-Press Drag Reorder ---------- */
function isNodeVisible(node) {
  return Boolean(node && node.isConnected && node.getClientRects().length > 0);
}

function itemForCard(card) {
  const id = Number(card && card.dataset ? card.dataset.id : 0);
  if (!id) return null;
  return state.items.find((item) => item.id === id) || null;
}

function visiblePartitionIds(pinned) {
  const list = $('item-list');
  const ids = [];
  for (const node of list.children) {
    if (!node.matches('.item-row, .gallery-item')) continue;
    if (!isNodeVisible(node)) continue;
    const item = itemForCard(node);
    if (!item || item.completed) continue;
    if (Boolean(item.pinned) !== pinned) continue;
    ids.push(item.id);
  }
  return ids;
}

function sameIdOrder(a, b) {
  if (a.length !== b.length) return false;
  for (let i = 0; i < a.length; i++) {
    if (a[i] !== b[i]) return false;
  }
  return true;
}

function resetDragState() {
  cancelPendingPress();
  if (state.drag) {
    const { card, mode, pointerId, autoScrollRaf } = state.drag;
    if (autoScrollRaf) {
      cancelAnimationFrame(autoScrollRaf);
      state.drag.autoScrollRaf = 0;
    }
    if (card) {
      card.classList.remove('is-dragging');
      try {
        if (
          mode === 'pointer' &&
          pointerId !== undefined &&
          card.hasPointerCapture?.(pointerId)
        ) {
          card.releasePointerCapture(pointerId);
        }
      } catch {}
    }
  }
  state.drag = null;
  state.deferredReorderSync = false;
  state.suppressClickUntil = 0;
  document.body.classList.remove('dragging-active');
}

function cancelPendingPress() {
  if (state.press && state.press.timer) {
    clearTimeout(state.press.timer);
  }
  state.press = null;
}

function findListTarget(candidates, pointerY) {
  let target = null;
  let after = false;
  for (const cand of candidates) {
    const rect = cand.getBoundingClientRect();
    if (rect.width === 0 && rect.height === 0) continue;
    const midY = rect.top + rect.height / 2;
    if (pointerY < midY) {
      return { target: cand, after: false };
    }
    target = cand;
    after = true;
  }
  return target ? { target, after } : null;
}

function findGalleryTarget(candidates, pointerX, pointerY, dragCard) {
  const dragRect = dragCard.getBoundingClientRect();
  const virtual = {
    left: pointerX - dragRect.width / 2,
    right: pointerX + dragRect.width / 2,
    top: pointerY - dragRect.height / 2,
    bottom: pointerY + dragRect.height / 2,
  };

  let overlapBest = null;
  let overlapArea = 0;
  let overlapDist = Infinity;
  let nearestBest = null;
  let nearestDist = Infinity;

  for (const cand of candidates) {
    const rect = cand.getBoundingClientRect();
    if (rect.width === 0 || rect.height === 0) continue;
    const cx = rect.left + rect.width / 2;
    const cy = rect.top + rect.height / 2;
    const dist = (pointerX - cx) ** 2 + (pointerY - cy) ** 2;
    const overlapW = Math.max(0, Math.min(virtual.right, rect.right) - Math.max(virtual.left, rect.left));
    const overlapH = Math.max(0, Math.min(virtual.bottom, rect.bottom) - Math.max(virtual.top, rect.top));
    const area = overlapW * overlapH;

    if (area > 0 && (area > overlapArea || (area === overlapArea && dist < overlapDist))) {
      overlapArea = area;
      overlapDist = dist;
      overlapBest = { target: cand, rect, cx, cy };
    }
    if (dist < nearestDist) {
      nearestDist = dist;
      nearestBest = { target: cand, rect, cx, cy };
    }
  }

  const chosen = overlapBest || nearestBest;
  if (!chosen) return null;

  let after;
  if (overlapBest) {
    if (pointerY > chosen.cy) after = true;
    else if (pointerY < chosen.cy) after = false;
    else after = pointerX > chosen.cx;
  } else if (pointerY > chosen.cy + chosen.rect.height * 0.15) {
    after = true;
  } else if (pointerY < chosen.cy - chosen.rect.height * 0.15) {
    after = false;
  } else {
    after = pointerX > chosen.cx;
  }
  return { target: chosen.target, after };
}

function canStartDragFromTarget(target) {
  const list = $('item-list');
  const card = target && target.closest
    ? target.closest('.item-row, .gallery-item')
    : null;
  if (!card || !list || !list.contains(card)) return null;
  if (
    target.closest(
      'button, a:not(.file-hit):not(.todo-file-hit), input, textarea, label, .row-meta, .row-detail, .att-download-list'
    )
  ) {
    return null;
  }
  const item = itemForCard(card);
  if (!item || item.completed) return null;
  return { card, item };
}

function beginPress({ mode, pointerId, touchId, card, item, clientX, clientY }) {
  cancelPendingPress();
  const delay = mode === 'touch' ? 260 : 280;
  const press = {
    mode,
    pointerId,
    touchId,
    card,
    itemId: item.id,
    pinned: Boolean(item.pinned),
    startX: clientX,
    startY: clientY,
    lastX: clientX,
    lastY: clientY,
    timer: null,
  };
  press.timer = setTimeout(() => {
    if (state.press !== press) return;
    state.press = null;
    activateDrag(press);
  }, delay);
  state.press = press;
}

function activateDrag(press) {
  const card = press.card;
  if (!card || !card.isConnected || state.editingId || state.drag) return;
  const list = $('item-list');
  if (!list || !list.contains(card)) return;
  const item = itemForCard(card);
  if (!item || item.completed) return;

  try {
    window.getSelection?.()?.removeAllRanges();
  } catch {}
  try {
    navigator.vibrate?.(15);
  } catch {}

  const pinned = Boolean(item.pinned);
  state.drag = {
    mode: press.mode,
    pointerId: press.pointerId,
    touchId: press.touchId,
    card,
    itemId: item.id,
    pinned,
    startX: press.startX,
    startY: press.startY,
    lastX: press.lastX,
    lastY: press.lastY,
    originalOrder: visiblePartitionIds(pinned),
    autoScrollRaf: 0,
  };
  if (press.mode === 'pointer') {
    try {
      if (press.pointerId !== undefined && typeof card.setPointerCapture === 'function') {
        card.setPointerCapture(press.pointerId);
      }
    } catch {}
  }
  card.classList.add('is-dragging');
  document.body.classList.add('dragging-active');
}

function reorderAtPoint(clientX, clientY) {
  const drag = state.drag;
  if (!drag) return;
  const list = $('item-list');
  if (!list) return;

  const candidates = [];
  for (const node of list.children) {
    if (node === drag.card) continue;
    if (!node.matches('.item-row, .gallery-item')) continue;
    if (!isNodeVisible(node)) continue;
    const item = itemForCard(node);
    if (!item || item.completed) continue;
    if (Boolean(item.pinned) !== drag.pinned) continue;
    candidates.push(node);
  }
  if (candidates.length === 0) return;

  const isGallery = list.classList.contains('gallery-mode');
  const hit = isGallery
    ? findGalleryTarget(candidates, clientX, clientY, drag.card)
    : findListTarget(candidates, clientY);
  if (!hit) return;

  const beforeNode = hit.after ? hit.target.nextElementSibling : hit.target;
  if (beforeNode === drag.card) return;
  if (drag.card.parentNode === list && drag.card.nextElementSibling === beforeNode) return;
  list.insertBefore(drag.card, beforeNode || null);
}

function runDragAutoScroll() {
  const drag = state.drag;
  if (!drag || !drag.autoScrollRaf) return;
  drag.autoScrollRaf = 0;

  const edge = 64;
  let delta = 0;
  if (drag.lastY < edge) {
    const proximity = Math.min(1, Math.max(0, (edge - drag.lastY) / edge));
    delta = -Math.max(1, Math.ceil(10 * proximity));
  } else if (drag.lastY > window.innerHeight - edge) {
    const proximity = Math.min(
      1,
      Math.max(0, (drag.lastY - (window.innerHeight - edge)) / edge)
    );
    delta = Math.max(1, Math.ceil(10 * proximity));
  }
  if (!delta) return;

  window.scrollBy(0, delta);
  if (state.drag !== drag) return;
  reorderAtPoint(drag.lastX, drag.lastY);
  if (state.drag === drag) {
    drag.autoScrollRaf = requestAnimationFrame(runDragAutoScroll);
  }
}

function updateDragPosition(clientX, clientY) {
  const drag = state.drag;
  if (!drag) return;
  drag.lastX = clientX;
  drag.lastY = clientY;
  reorderAtPoint(clientX, clientY);

  const edge = 64;
  const atEdge = clientY < edge || clientY > window.innerHeight - edge;
  if (atEdge) {
    if (!drag.autoScrollRaf) {
      drag.autoScrollRaf = requestAnimationFrame(runDragAutoScroll);
    }
  } else if (drag.autoScrollRaf) {
    cancelAnimationFrame(drag.autoScrollRaf);
    drag.autoScrollRaf = 0;
  }
}

function findTouchById(touches, id) {
  for (let i = 0; i < touches.length; i++) {
    if (touches[i].identifier === id) return touches[i];
  }
  return null;
}

function handlePointerDown(e) {
  state.suppressClickUntil = 0;
  if (e.pointerType === 'touch') return;
  if (!state.authenticated || state.drag || state.editingId) return;
  if (e.pointerType === 'mouse' && e.button !== 0) return;
  if (e.isPrimary === false) return;

  const hit = canStartDragFromTarget(e.target);
  if (!hit) return;
  try {
    if (window.getSelection && window.getSelection().toString()) return;
  } catch {}

  beginPress({
    mode: 'pointer',
    pointerId: e.pointerId,
    card: hit.card,
    item: hit.item,
    clientX: e.clientX,
    clientY: e.clientY,
  });
}

function handlePointerMove(e) {
  if (e.pointerType === 'touch') return;
  if (state.drag) {
    if (state.drag.mode === 'pointer' && e.pointerId === state.drag.pointerId) {
      if (e.cancelable) e.preventDefault();
      updateDragPosition(e.clientX, e.clientY);
    }
    return;
  }
  const press = state.press;
  if (!press || press.mode !== 'pointer' || e.pointerId !== press.pointerId) return;
  press.lastX = e.clientX;
  press.lastY = e.clientY;
  const dx = e.clientX - press.startX;
  const dy = e.clientY - press.startY;
  if (Math.hypot(dx, dy) > 8) cancelPendingPress();
}

function handleTouchStart(e) {
  state.suppressClickUntil = 0;
  if (!state.authenticated || state.editingId) return;
  if (e.touches.length !== 1) {
    cancelPendingPress();
    if (state.drag && state.drag.mode === 'touch') finishDrag(false);
    return;
  }
  if (state.drag) return;

  const hit = canStartDragFromTarget(e.target);
  if (!hit) return;
  const touch = e.touches[0];
  if (!touch) return;
  beginPress({
    mode: 'touch',
    touchId: touch.identifier,
    card: hit.card,
    item: hit.item,
    clientX: touch.clientX,
    clientY: touch.clientY,
  });
}

function handleTouchMove(e) {
  if (state.drag && state.drag.mode === 'touch') {
    if (e.touches.length > 1) {
      finishDrag(false);
      return;
    }
    const drag = state.drag;
    const touch = findTouchById(e.touches, drag.touchId) || e.touches[0];
    if (!touch) return;
    if (e.cancelable) e.preventDefault();
    updateDragPosition(touch.clientX, touch.clientY);
    return;
  }

  const press = state.press;
  if (!press || press.mode !== 'touch') return;
  if (e.touches.length > 1) {
    cancelPendingPress();
    return;
  }
  const touch = findTouchById(e.touches, press.touchId);
  if (!touch) return;
  press.lastX = touch.clientX;
  press.lastY = touch.clientY;
  if (Math.hypot(touch.clientX - press.startX, touch.clientY - press.startY) > 12) {
    cancelPendingPress();
  }
}

function handleTouchEnd(e) {
  if (
    state.press?.mode === 'touch' &&
    (e.touches.length === 0 || findTouchById(e.changedTouches, state.press.touchId))
  ) {
    cancelPendingPress();
  }
  if (
    state.drag?.mode === 'touch' &&
    (e.touches.length === 0 || findTouchById(e.changedTouches, state.drag.touchId))
  ) {
    finishDrag(true);
  }
}

function handleTouchCancel() {
  if (state.press?.mode === 'touch') cancelPendingPress();
  if (state.drag?.mode === 'touch') finishDrag(false);
}

function applyOptimisticReorder(affectedIds) {
  const itemById = new Map(state.items.map((item) => [item.id, item]));
  const affected = affectedIds.map((id) => itemById.get(id)).filter(Boolean);
  if (affected.length < 2) return;
  const slots = affected
    .map((item) => Number(item.sortOrder || item.id || 0))
    .sort((a, b) => b - a);
  affected.forEach((item, index) => {
    item.sortOrder = slots[index];
  });
  state.items.sort(compareItems);
}

function finishDrag(commit = true) {
  const drag = state.drag;
  if (!drag) return;
  const card = drag.card;

  if (drag.autoScrollRaf) {
    cancelAnimationFrame(drag.autoScrollRaf);
    drag.autoScrollRaf = 0;
  }
  state.drag = null;
  card.classList.remove('is-dragging');
  document.body.classList.remove('dragging-active');
  try {
    if (
      drag.mode === 'pointer' &&
      drag.pointerId !== undefined &&
      card.hasPointerCapture?.(drag.pointerId)
    ) {
      card.releasePointerCapture(drag.pointerId);
    }
  } catch {}
  state.suppressClickUntil = Date.now() + 350;

  const newOrder = visiblePartitionIds(drag.pinned);
  const changed = !sameIdOrder(drag.originalOrder, newOrder);

  if (!commit) {
    if (changed) reconcileItems(state.items, state.hasMore);
    if (state.deferredReorderSync) {
      state.deferredReorderSync = false;
      scheduleWakeupSync();
    }
    if (state.syncPendingAgain && !state.syncInFlight) {
      state.syncPendingAgain = false;
      syncIncremental();
    }
    return;
  }

  let reorderPromise = null;
  if (changed) {
    const oldIndex = drag.originalOrder.indexOf(drag.itemId);
    const newIndex = newOrder.indexOf(drag.itemId);
    const start = Math.min(oldIndex, newIndex);
    const end = Math.max(oldIndex, newIndex);
    const affectedIds =
      oldIndex >= 0 && newIndex >= 0 ? newOrder.slice(start, end + 1) : newOrder;
    if (affectedIds.length > 200) {
      reconcileItems(state.items, state.hasMore);
      showNotice(t('reorderFailed'));
    } else if (affectedIds.length >= 2) {
      const prevOrders = new Map(
        affectedIds.map((id) => [id, state.items.find((m) => m.id === id)?.sortOrder])
      );
      applyOptimisticReorder(affectedIds);
      state.listGeneration += 1;
      const reorderAuthGen = state.authGeneration;
      const reorderListGen = state.listGeneration;
      syncPinnedHeader();
      reorderPromise = apiFetch('/api/messages/reorder', {
        method: 'PATCH',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ ids: affectedIds }),
      }).catch(() => {
        if (reorderAuthGen !== state.authGeneration || reorderListGen !== state.listGeneration) return;
        for (const [id, sortOrder] of prevOrders) {
          const item = state.items.find((m) => m.id === id);
          if (item) item.sortOrder = sortOrder;
        }
        state.items.sort(compareItems);
        reconcileItems(state.items, state.hasMore);
        showNotice(t('reorderFailed'));
        syncIncremental();
      });
    }
  }

  if (state.deferredReorderSync) {
    state.deferredReorderSync = false;
    if (reorderPromise) reorderPromise.finally(() => scheduleWakeupSync());
    else scheduleWakeupSync();
  }
  if (state.syncPendingAgain && !state.syncInFlight) {
    state.syncPendingAgain = false;
    if (reorderPromise) reorderPromise.finally(() => syncIncremental());
    else syncIncremental();
  }
}

function handlePointerUp(e) {
  if (e.pointerType === 'touch') return;
  if (
    state.press?.mode === 'pointer' &&
    e.pointerId === state.press.pointerId
  ) {
    cancelPendingPress();
    return;
  }
  if (
    state.drag?.mode === 'pointer' &&
    e.pointerId === state.drag.pointerId
  ) {
    finishDrag(true);
  }
}

function handlePointerCancel(e) {
  if (state.press?.mode === 'pointer' && e.pointerId === state.press.pointerId) {
    cancelPendingPress();
    return;
  }
  if (state.drag?.mode === 'pointer' && e.pointerId === state.drag.pointerId) {
    finishDrag(false);
  }
}

function suppressDragClick(e) {
  if (Date.now() < state.suppressClickUntil) {
    e.preventDefault();
    e.stopPropagation();
    state.suppressClickUntil = 0;
  }
}

/* ---------- Events ---------- */
function bindEvents() {
  if (authChannel) {
    authChannel.onmessage = (event) => {
      if (event.data && event.data.type === 'auth-changed') {
        if (
          state.authenticated &&
          event.data.spaceId !== undefined &&
          event.data.spaceId === state.spaceId
        ) {
          return;
        }
        revalidateSession();
      }
    };
  }

  $('login-form').addEventListener('submit', handleLoginSubmit);
  $('logout-btn').addEventListener('click', handleLogout);
  $('storage-text').addEventListener('click', (e) => {
    e.stopPropagation();
    toggleStoragePopover();
  });
  $('storage-popover').addEventListener('click', (e) => {
    e.stopPropagation();
  });
  document.addEventListener('click', (e) => {
    if (!state.storageOpen) return;
    const pop = $('storage-popover');
    const btn = $('storage-text');
    if (pop && pop.contains(e.target)) return;
    if (btn && btn.contains(e.target)) return;
    closeStoragePopover();
  });
  if (window.visualViewport) {
    window.visualViewport.addEventListener('resize', syncStoragePopoverViewportCap);
  }
  $('lang-toggle').addEventListener('click', () => {
    toggleLang();
    updateDynamicI18n();
  });
  $('theme-toggle').addEventListener('click', toggleTheme);
  $('pinned-header').addEventListener('click', () => {
    state.pinnedCollapsed = !state.pinnedCollapsed;
    savePinnedCollapsed();
    syncPinnedHeader();
  });

  const itemList = $('item-list');
  itemList.addEventListener('pointerdown', handlePointerDown);
  itemList.addEventListener('touchstart', handleTouchStart, { passive: true });
  itemList.addEventListener('click', suppressDragClick, true);
  itemList.addEventListener('contextmenu', (e) => {
    if (state.press || state.drag) e.preventDefault();
  });
  itemList.addEventListener('dragstart', (e) => {
    if (state.drag) e.preventDefault();
  });
  document.addEventListener('pointermove', handlePointerMove, { passive: false });
  document.addEventListener('pointerup', handlePointerUp);
  document.addEventListener('pointercancel', handlePointerCancel);
  document.addEventListener('touchmove', handleTouchMove, { passive: false });
  document.addEventListener('touchend', handleTouchEnd, { passive: true });
  document.addEventListener('touchcancel', handleTouchCancel, { passive: true });
  window.addEventListener('scroll', () => {
    if (state.press) cancelPendingPress();
  }, true);

  document.querySelectorAll('.filter-tab').forEach((btn) => {
    btn.addEventListener('click', () => {
      const next = btn.dataset.type;
      if (next === state.filterType) return;
      state.filterType = next;
      clearPendingSendKey();
      document.querySelectorAll('.filter-tab').forEach((b) =>
        b.classList.toggle('active', b.dataset.type === next)
      );
      syncComposerMode();
      syncTodoClearBar();
      loadItems({ reset: true });
    });
  });

  $('todo-clear-btn').addEventListener('click', handleClearCompletedTodos);

  $('search-input').addEventListener('input', (e) => {
    const val = e.target.value.trim();
    $('search-clear').classList.toggle('hidden', !val);
    clearTimeout(state.searchTimer);
    state.searchTimer = setTimeout(() => {
      state.searchTimer = null;
      if (val === state.searchQuery) return;
      state.searchQuery = val;
      loadItems({ reset: true });
    }, 200);
  });

  $('search-clear').addEventListener('click', () => {
    clearTimeout(state.searchTimer);
    state.searchTimer = null;
    $('search-input').value = '';
    $('search-clear').classList.add('hidden');
    state.searchQuery = '';
    loadItems({ reset: true });
    $('search-input').focus();
  });

  $('load-more-btn').addEventListener('click', () => {
    if (state.items.length === 0) return;
    loadItems({ reset: false, before: state.items[state.items.length - 1].id });
  });

  $('msg-input').addEventListener('input', () => {
    clearPendingSendKey();
    autoResizeInput();
    saveDraft($('msg-input').value);
  });

  $('msg-input').addEventListener('keydown', (e) => {
    if (!e.isComposing && !isTouchDevice()) {
      if (e.key === 'Enter' && e.altKey && !e.shiftKey && !e.ctrlKey && !e.metaKey) {
        e.preventDefault();
        handleSend(true);
      } else if (e.key === 'Enter' && !e.shiftKey && !e.altKey && !e.ctrlKey && !e.metaKey) {
        e.preventDefault();
        handleSend(false);
      }
    }
  });

  $('send-todo-btn').addEventListener('click', () => handleSend(true));
  $('send-btn').addEventListener('click', () => handleSend(false));
  $('paste-send-btn').addEventListener('click', handlePasteAndSend);

  $('pick-image-btn').addEventListener('click', () => $('image-input').click());
  $('pick-file-btn').addEventListener('click', () => $('file-input').click());

  $('image-input').addEventListener('change', (e) => {
    const files = Array.from(e.target.files || []);
    e.target.value = '';
    if (files.length) {
      addPendingFiles(files);
      $('msg-input').focus();
    }
  });

  $('file-input').addEventListener('change', (e) => {
    const files = Array.from(e.target.files || []);
    e.target.value = '';
    if (files.length) {
      addPendingFiles(files);
      $('msg-input').focus();
    }
  });

  $('upload-cancel').addEventListener('click', () => {
    state.uploadQueueAborted = true;
    if (state.activeUploadXHR) state.activeUploadXHR.abort();
  });

  // Global Ctrl+V anywhere
  document.addEventListener('paste', (e) => {
    if (!state.authenticated) return;
    const cd = e.clipboardData;
    if (!cd) return;

    const files = [];
    for (const item of cd.items || []) {
      if (item.kind === 'file') {
        const f = item.getAsFile();
        if (f) {
          let named = f;
          if (!f.name || f.name === 'image.png') {
            const stamp = new Date().toISOString().replace(/[:.]/g, '-').slice(0, 19);
            const ext = (f.type && f.type.split('/')[1]) || 'png';
            named = new File([f], `clip-${stamp}.${ext}`, { type: f.type });
          }
          files.push(named);
        }
      }
    }
    if (files.length > 0) {
      e.preventDefault();
      addPendingFiles(files);
      $('msg-input').focus();
      return;
    }

    const activeTag = document.activeElement && document.activeElement.tagName;
    if (activeTag !== 'INPUT' && activeTag !== 'TEXTAREA') {
      const text = cd.getData('text/plain');
      if (text) {
        e.preventDefault();
        const ta = $('msg-input');
        ta.value = ta.value ? `${ta.value}\n${text}` : text;
        clearPendingSendKey();
        saveDraft(ta.value);
        autoResizeInput();
        ta.focus();
      }
    }
  });

  // Global Drag & Drop
  window.addEventListener('dragenter', (e) => {
    if (!state.authenticated) return;
    if (!e.dataTransfer || !Array.from(e.dataTransfer.types).includes('Files')) return;
    e.preventDefault();
    state.dragDepth += 1;
    $('drop-overlay').classList.remove('hidden');
  });

  window.addEventListener('dragover', (e) => {
    if (!state.authenticated) return;
    if (state.dragDepth > 0) e.preventDefault();
  });

  window.addEventListener('dragleave', (e) => {
    if (!state.authenticated) return;
    state.dragDepth = Math.max(0, state.dragDepth - 1);
    if (state.dragDepth === 0) $('drop-overlay').classList.add('hidden');
  });

  window.addEventListener('drop', (e) => {
    if (!state.authenticated) return;
    e.preventDefault();
    state.dragDepth = 0;
    $('drop-overlay').classList.add('hidden');
    const files = Array.from((e.dataTransfer && e.dataTransfer.files) || []);
    if (files.length > 0) {
      addPendingFiles(files);
      $('msg-input').focus();
    }
  });

  // Lightbox controls + swipe + double-tap/double-click zoom
  $('lightbox-close').addEventListener('click', closeLightbox);
  $('lightbox-prev').addEventListener('click', () => stepLightbox(-1));
  $('lightbox-next').addEventListener('click', () => stepLightbox(1));
  $('lightbox-copy').addEventListener('click', () => {
    const cur = state.lightboxImages[state.lightboxIndex];
    if (cur) copyImageSilent(cur.itemId, $('lightbox-copy'), { id: cur.attId });
  });
  $('lightbox').addEventListener('click', (e) => {
    if (e.target === $('lightbox') || e.target.classList.contains('lightbox-stage')) closeLightbox();
  });

  const lbImg = $('lightbox-img');
  lbImg.addEventListener('dblclick', (e) => {
    e.stopPropagation();
    setLightboxZoom(!state.lightboxZoomed);
  });

  let touchStartX = 0;
  let touchStartY = 0;
  let lastTapAt = 0;
  const lbStage = document.querySelector('.lightbox-stage');
  lbStage.addEventListener('touchstart', (e) => {
    if (e.touches.length !== 1) return;
    touchStartX = e.touches[0].clientX;
    touchStartY = e.touches[0].clientY;
  }, { passive: true });

  lbStage.addEventListener('touchend', (e) => {
    if (e.changedTouches.length !== 1) return;
    const dx = e.changedTouches[0].clientX - touchStartX;
    const dy = e.changedTouches[0].clientY - touchStartY;

    if (!state.lightboxZoomed && Math.abs(dx) > 48 && Math.abs(dy) < 60) {
      stepLightbox(dx < 0 ? 1 : -1);
      lastTapAt = 0;
      return;
    }
    if (Math.abs(dx) < 12 && Math.abs(dy) < 12 && e.target === lbImg) {
      const now = Date.now();
      if (now - lastTapAt < 300) {
        setLightboxZoom(!state.lightboxZoomed);
        lastTapAt = 0;
      } else {
        lastTapAt = now;
      }
    }
  }, { passive: true });

  // Keyboard shortcuts
  document.addEventListener('keydown', (e) => {
    if (!$('lightbox').classList.contains('hidden')) {
      if (e.key === 'Escape') closeLightbox();
      else if (e.key === 'ArrowLeft') stepLightbox(-1);
      else if (e.key === 'ArrowRight') stepLightbox(1);
      return;
    }
    if (e.key === 'Escape' && state.storageOpen) {
      closeStoragePopover();
      return;
    }

    const inInput = ['INPUT', 'TEXTAREA'].includes(document.activeElement && document.activeElement.tagName);
    if (!state.authenticated) return;

    if (e.key === '/' && !inInput) {
      e.preventDefault();
      $('search-input').focus();
    } else if (e.key === 'Escape' && document.activeElement === $('search-input')) {
      $('search-input').blur();
    } else if (e.altKey && !e.ctrlKey && !e.metaKey && e.key.toLowerCase() === 'c' && !inInput) {
      const latestText = state.items.find(
        (m) => m.type === 'text' && !(state.pinnedCollapsed && m.pinned && !m.completed)
      );
      if (latestText) {
        e.preventDefault();
        const node = state.itemNodes.get(latestText.id);
        const copyBtn = node ? node.querySelector('[data-action="copy"]') : null;
        copyTextSilent(latestText.content, copyBtn);
      }
    }
  });

  // Bulletproof wakeup sync: visibilitychange, pageshow (bfcache), focus, online
  const onWakeup = () => {
    if (!state.authenticated) return;
    revalidateSession();
    if (document.title !== 'Tooko') document.title = 'Tooko';
    probeWebSocketAlive();
    scheduleWakeupSync();
    if (!state.wsConnected && document.visibilityState === 'visible') {
      startFallbackPoll();
    }
  };

  document.addEventListener('visibilitychange', () => {
    if (document.visibilityState === 'visible') {
      onWakeup();
    } else {
      cancelPendingPress();
      if (state.drag) finishDrag(false);
      stopFallbackPoll();
    }
  });
  window.addEventListener('pageshow', () => {
    if (document.visibilityState === 'visible') onWakeup();
  });
  window.addEventListener('focus', () => {
    if (document.visibilityState === 'visible') onWakeup();
  });
  window.addEventListener('online', onWakeup);
  window.addEventListener('storage', (e) => {
    if (!state.authenticated || !e.key) return;
    if (e.key === pinnedCollapsedStorageKey()) {
      state.pinnedCollapsed = e.newValue === '1';
      syncPinnedHeader();
    }
  });

  setInterval(refreshRelativeTimes, 60000);
}

/* ---------- Boot ---------- */
function registerSW() {
  if ('serviceWorker' in navigator && window.isSecureContext) {
    navigator.serviceWorker.register('/sw.js').catch(() => {});
  }
}

initTheme();
applyStaticI18n();
syncComposerMode();
bindEvents();
registerSW();
checkAuth();
