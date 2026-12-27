const LANG_KEY = 'tooko-lang';

const STRINGS = {
  zh: {
    switchTheme: '切换主题',
    themeSystem: '主题：跟随系统（点击切换浅色）',
    themeLight: '主题：浅色（点击切换深色）',
    themeDark: '主题：深色（点击跟随系统）',
    switchLanguage: '切换语言',
    signOut: '退出',
    wsLive: '实时同步中',
    wsReconnecting: '重连中',
    wsConnecting: '连接中',
    storageUsed: '已用文件空间',
    storageHeading: '存储空间',
    storageImages: '图片',
    storageFiles: '文件',
    storageKept: '保留',
    storageExpirable: '临时',
    storageItemKept: '保留',
    storageItemExpirable: '临时',
    storageQuotaOf: '{used} / {quota}',
    storageRuleDays: '{days} 天',
    storageApplyExisting: '同步更新现有临时附件',
    storageOtherSpaces: '其他空间',
    storageNoOtherSpaces: '暂无其他空间',
    storageLargest: '最大附件',
    storageNoAttachments: '暂无附件',
    storagePurgeBtn: '清理临时附件 ({size})',
    storageConfirmPurge: '确认清理',
    storageExtend7: '延长7天',
    storageExtend30: '延长30天',
    storageKeepPermanent: '永久保留',
    resetExpiry: '恢复默认',
    reset7d: '恢复7天',
    storageSpaces: '空间管理',
    inviteToggleShow: '+ 邀请',
    inviteToggleHide: '− 邀请',
    inviteSuggestedSpace: '建议空间 ID（可选）',
    inviteRetentionLabel: '保留',
    inviteTtlLabel: '有效期',
    inviteTtl1h: '1 小时',
    inviteTtl24h: '24 小时',
    inviteTtl7d: '7 天',
    inviteCreate: '生成并复制链接',
    inviteLinkCopied: '已复制链接',
    inviteActive: '有效邀请',
    inviteLoading: '加载中…',
    inviteNone: '暂无有效邀请',
    inviteAnySpace: '任意空间',
    inviteRevoke: '撤销',
    inviteExpired: '已失效',
    inviteExpiresInHours: '{n} 小时后失效',
    inviteExpiresInDays: '{n} 天后失效',
    spaceSuspended: '已停用',
    spaceSuspend: '停用',
    spaceEnable: '启用',
    spaceBadgeTitle: '当前空间：{space}',
    spaceChanged: '当前空间已切换，已刷新视图',

    loginPassword: '密码',
    loginSubmit: '进入',

    composerLabel: '发送',
    composerPlaceholder: '写点什么，或粘贴 / 拖入文件',
    composerTodoPlaceholder: '添加待办，或粘贴 / 拖入文件',
    paste: '粘贴',
    pasteTitle: '读取剪贴板并发送',
    image: '图片',
    imageTitle: '上传图片',
    file: '文件',
    fileTitle: '上传文件',
    todo: '待办',
    todoTitle: '发送为待办 (Alt+Enter)',
    composerNormal: '普通',
    composerNormalTitle: '发送为普通记录 (Alt+Enter)',
    composerSendTodo: '发待办',
    send: '发送',
    cancel: '取消',
    dropAttach: '松开添加附件',

    filterSearch: '筛选与搜索',
    tabAll: '全部',
    tabText: '文本',
    tabImages: '图片',
    tabFiles: '文件',
    tabTodo: '待办',
    search: '搜索',
    clear: '清除',
    clearCompletedPlain: '清除已完成',
    clearCompleted: '清除已完成 ({n})',
    confirmClear: '确认清除',
    noItems: '暂无内容',
    noMatches: '无匹配结果',
    loadMore: '加载更多',
    pinnedGroup: '置顶 · {n}',
    collapsePinned: '收起',
    expandPinned: '展开',
    reorderFailed: '排序保存失败，已恢复',

    typeText: '文本',
    typeImage: '图片',
    typeFile: '文件',
    typeTodo: '待办',
    typeImagesCount: '{n}图',
    typeFilesCount: '{n}文件',
    pinned: '置顶',
    done: '已完成',
    justNow: '刚刚',
    minutesAgo: '{n}分钟前',
    yesterday: '昨天 {time}',
    expiringSoon: '即将清理',
    expiresInHours: '{n}小时后过期',
    expiresInDays: '{n}天后过期',
    sentAt: '发送于 {time}',
    expiresAtTitle: '到期时间 {time}',
    expandDetails: '点击展开详细信息',

    copy: '复制',
    copyText: '复制文字',
    copyImage: '复制图片',
    copyFileContent: '复制文件内容',
    copyFilename: '复制文件名',
    copyNote: '复制备注',
    edit: '编辑',
    download: '下载',
    downloadImage: '下载原图',
    pin: '置顶',
    unpin: '取消置顶',
    createShare10m: '生成 10 分钟临时分享链接',
    share: '分享',
    delete: '删除',
    confirm: '确认',
    expand: '展开',
    collapse: '收起',
    markDone: '标记为已完成',
    markUndone: '标记为未完成',
    untitledFile: '未命名文件',
    imageCount: '{n} 张',
    fileCount: '{n} 个',
    downloadAttachments: '下载全部附件',

    detailSent: '发送',
    detailUpdated: '更新',
    detailDevice: '设备',
    detailTodo: '待办',
    detailCompleted: '已完成',
    detailOpen: '未完成',
    detailLength: '字数',
    chars: '{n} 字',
    detailRetention: '保留',
    permanent: '永久',
    detailSize: '大小',
    detailDimensions: '尺寸',
    pinnedKept: '已置顶 · 免清理',
    todoKept: '待办中 · 免清理',
    detailExpires: '过期',
    expiryValue: '{remaining}（{time}）',
    detailName: '名称',
    detailNote: '备注',
    convertToTodo: '转为待办',
    removeFromTodo: '移出待办',

    shareLabel: '分享',
    ttl10m: '10分',
    ttl1h: '1时',
    ttl24h: '24时',
    copyLink: '复制链接',
    copied: '已复制',
    qrCode: '二维码',
    revokeShare: '撤销',
    shareRevoked: '已撤销',
    shareExpiresAt: '有效期至 {time}',

    editHint: 'Ctrl+Enter 保存 · Esc 取消',
    save: '保存',
    close: '关闭',
    previous: '上一张',
    next: '下一张',

    storageRuleFiles: '文件 {days} 天清理，文本永久',
    storageRuleAll: '全部永久保留',
    storageTitle: '文件空间（{rule}，单文件上限 {max} MB）',
    loginAgain: '请重新登录',
    requestFailed: '请求失败 ({status})',
    contentEmpty: '内容不能为空',
    createShareFailed: '生成分享链接失败',
    shareFailed: '分享失败',
    shareQuotaExceeded: '空间容量不足，分享未保存',
    shareTooLarge: '分享内容超过大小限制',
    shareNetworkError: '分享时网络错误',
    shareUnauthorized: '请先登录后再分享',
    remarkTooLarge: '备注超过大小限制',
    copyFailed: '复制失败',
    readFileFailed: '读取文件失败',
    copyImageUnsupported: '当前环境不支持复制图片，请点击下载',
    copyImageFailed: '复制图片失败',
    pasteDirect: '请直接按 Ctrl+V 粘贴',
    clipboardEmpty: '剪贴板为空',
    clipboardDenied: '未授予剪贴板权限，请直接 Ctrl+V',
    fileTooLarge: '「{name}」超过 {max} MB 上限',
    tooManyFiles: '单次最多上传 32 个文件',
    batchTooLarge: '单次上传总大小超过 {max} MB 限制',
    filesFailed: '{n} 个文件上传失败，其余已完成',
    uploadFailed: '「{name}」上传失败 ({status})',
    uploadNetworkError: '「{name}」网络错误',
  },
  en: {
    switchTheme: 'Switch theme',
    themeSystem: 'Theme: System (click for Light)',
    themeLight: 'Theme: Light (click for Dark)',
    themeDark: 'Theme: Dark (click for System)',
    switchLanguage: 'Switch language',
    signOut: 'Sign out',
    wsLive: 'Live sync',
    wsReconnecting: 'Reconnecting',
    wsConnecting: 'Connecting',
    storageUsed: 'Storage used',
    storageHeading: 'Storage',
    storageImages: 'Images',
    storageFiles: 'Files',
    storageKept: 'Kept',
    storageExpirable: 'Temp',
    storageItemKept: 'Kept',
    storageItemExpirable: 'Temp',
    storageQuotaOf: '{used} / {quota}',
    storageRuleDays: '{days} days',
    storageApplyExisting: 'Also update existing temp attachments',
    storageOtherSpaces: 'Other spaces',
    storageNoOtherSpaces: 'No other spaces',
    storageLargest: 'Largest attachments',
    storageNoAttachments: 'No attachments',
    storagePurgeBtn: 'Clean temp attachments ({size})',
    storageConfirmPurge: 'Confirm purge',
    storageExtend7: 'Extend 7d',
    storageExtend30: 'Extend 30d',
    storageKeepPermanent: 'Keep forever',
    resetExpiry: 'Reset expiry',
    reset7d: 'Set 7d',
    storageSpaces: 'Spaces',
    inviteToggleShow: '+ Invite',
    inviteToggleHide: '− Invite',
    inviteSuggestedSpace: 'Suggested space ID (optional)',
    inviteRetentionLabel: 'Retention',
    inviteTtlLabel: 'Valid for',
    inviteTtl1h: '1h',
    inviteTtl24h: '24h',
    inviteTtl7d: '7d',
    inviteCreate: 'Create & copy link',
    inviteLinkCopied: 'Link copied',
    inviteActive: 'Active invites',
    inviteLoading: 'Loading…',
    inviteNone: 'No active invites',
    inviteAnySpace: 'Any space',
    inviteRevoke: 'Revoke',
    inviteExpired: 'Expired',
    inviteExpiresInHours: '{n}h left',
    inviteExpiresInDays: '{n}d left',
    spaceSuspended: 'Suspended',
    spaceSuspend: 'Suspend',
    spaceEnable: 'Enable',
    spaceBadgeTitle: 'Current space: {space}',
    spaceChanged: 'Active space changed; view refreshed',

    loginPassword: 'Password',
    loginSubmit: 'Enter',

    composerLabel: 'Send',
    composerPlaceholder: 'Write something, or paste / drop files',
    composerTodoPlaceholder: 'Add a todo, or paste / drop files',
    paste: 'Paste',
    pasteTitle: 'Paste from clipboard',
    image: 'Image',
    imageTitle: 'Upload image',
    file: 'File',
    fileTitle: 'Upload file',
    todo: 'Todo',
    todoTitle: 'Send as todo (Alt+Enter)',
    composerNormal: 'Note',
    composerNormalTitle: 'Send as normal item (Alt+Enter)',
    composerSendTodo: 'Add todo',
    send: 'Send',
    cancel: 'Cancel',
    dropAttach: 'Drop to attach',

    filterSearch: 'Filter and search',
    tabAll: 'All',
    tabText: 'Text',
    tabImages: 'Images',
    tabFiles: 'Files',
    tabTodo: 'Todo',
    search: 'Search',
    clear: 'Clear',
    clearCompletedPlain: 'Clear completed',
    clearCompleted: 'Clear completed ({n})',
    confirmClear: 'Confirm clear',
    noItems: 'No items yet',
    noMatches: 'No matching items',
    loadMore: 'Load more',
    pinnedGroup: 'Pinned · {n}',
    collapsePinned: 'Collapse',
    expandPinned: 'Expand',
    reorderFailed: 'Failed to save order; restored',

    typeText: 'Text',
    typeImage: 'Image',
    typeFile: 'File',
    typeTodo: 'Todo',
    typeImagesCount: '{n} imgs',
    typeFilesCount: '{n} files',
    pinned: 'Pinned',
    done: 'Done',
    justNow: 'Just now',
    minutesAgo: '{n}m ago',
    yesterday: 'Yesterday {time}',
    expiringSoon: 'Expiring soon',
    expiresInHours: 'Expires in {n}h',
    expiresInDays: 'Expires in {n}d',
    sentAt: 'Sent {time}',
    expiresAtTitle: 'Expires {time}',
    expandDetails: 'Click to expand details',

    copy: 'Copy',
    copyText: 'Copy text',
    copyImage: 'Copy image',
    copyFileContent: 'Copy file content',
    copyFilename: 'Copy filename',
    copyNote: 'Copy note',
    edit: 'Edit',
    download: 'Download',
    downloadImage: 'Download image',
    pin: 'Pin',
    unpin: 'Unpin',
    createShare10m: 'Create 10m share link',
    share: 'Share',
    delete: 'Delete',
    confirm: 'Confirm',
    expand: 'Expand',
    collapse: 'Collapse',
    markDone: 'Mark done',
    markUndone: 'Mark undone',
    untitledFile: 'Untitled file',
    imageCount: '{n}',
    fileCount: '{n}',
    downloadAttachments: 'Download attachments',

    detailSent: 'Sent',
    detailUpdated: 'Updated',
    detailDevice: 'Device',
    detailTodo: 'Todo',
    detailCompleted: 'Done',
    detailOpen: 'Open',
    detailLength: 'Length',
    chars: '{n} chars',
    detailRetention: 'Retention',
    permanent: 'Permanent',
    detailSize: 'Size',
    detailDimensions: 'Dimensions',
    pinnedKept: 'Pinned · kept',
    todoKept: 'Todo · kept',
    detailExpires: 'Expires',
    expiryValue: '{remaining} ({time})',
    detailName: 'Name',
    detailNote: 'Note',
    convertToTodo: 'Convert to todo',
    removeFromTodo: 'Remove from todo',

    shareLabel: 'Share',
    ttl10m: '10m',
    ttl1h: '1h',
    ttl24h: '24h',
    copyLink: 'Copy link',
    copied: 'Copied',
    qrCode: 'QR',
    revokeShare: 'Revoke',
    shareRevoked: 'Revoked',
    shareExpiresAt: 'Expires {time}',

    editHint: 'Ctrl+Enter to save · Esc to cancel',
    save: 'Save',
    close: 'Close',
    previous: 'Previous',
    next: 'Next',

    storageRuleFiles: 'Files kept {days}d, text kept forever',
    storageRuleAll: 'Everything kept forever',
    storageTitle: 'Storage ({rule}, {max} MB per file)',
    loginAgain: 'Please sign in again',
    requestFailed: 'Request failed ({status})',
    contentEmpty: 'Content cannot be empty',
    createShareFailed: 'Failed to create share link',
    shareFailed: 'Share failed',
    shareQuotaExceeded: 'Storage quota exceeded; share not saved',
    shareTooLarge: 'Shared content exceeds size limit',
    shareNetworkError: 'Network error while sharing',
    shareUnauthorized: 'Please sign in before sharing',
    remarkTooLarge: 'Remark exceeds size limit',
    copyFailed: 'Copy failed',
    readFileFailed: 'Failed to read file',
    copyImageUnsupported: 'Image copy is not supported here. Use download instead.',
    copyImageFailed: 'Failed to copy image',
    pasteDirect: 'Press Ctrl+V to paste',
    clipboardEmpty: 'Clipboard is empty',
    clipboardDenied: 'Clipboard permission denied. Press Ctrl+V instead.',
    fileTooLarge: '"{name}" exceeds the {max} MB limit',
    tooManyFiles: 'Up to 32 files per upload',
    batchTooLarge: 'Total upload exceeds the {max} MB limit',
    filesFailed: '{n} files failed; the rest finished',
    uploadFailed: '"{name}" upload failed ({status})',
    uploadNetworkError: '"{name}" network error',
  },
};

const SERVER_ERROR_TRANSLATIONS = {
  '尝试次数过多，请 5 分钟后再试': 'Too many attempts. Try again in 5 minutes.',
  '请求格式错误': 'Invalid request.',
  '密码错误': 'Incorrect password.',
  '加载失败': 'Failed to load.',
  '文本格式错误或超过大小限制': 'Invalid text or size limit exceeded.',
  '内容不能为空': 'Content cannot be empty.',
  '不支持的类型': 'Unsupported type.',
  '发送失败': 'Failed to send.',
  '无效的消息 ID': 'Invalid item ID.',
  '读取失败': 'Failed to read.',
  '消息不存在': 'Item not found.',
  '不支持的类型切换': 'Unsupported type change.',
  '仅支持编辑文本记录': 'Only text items can be edited.',
  '仅待办支持勾选完成': 'Only todos can be completed.',
  '更新失败': 'Failed to update.',
  '清理失败': 'Failed to clear.',
  '删除失败': 'Failed to delete.',
  '无效的上传请求': 'Invalid upload request.',
  '读取上传内容失败': 'Failed to read upload.',
  '未选择任何文件': 'No files selected.',
  '单次最多上传 32 个文件': 'Up to 32 files per upload.',
  '保存记录失败': 'Failed to save item.',
  '保存失败': 'Failed to save.',
  '备注超过大小限制': 'Remark exceeds size limit.',
  '请求来源无效': 'Invalid request origin.',
  '创建存储目录失败': 'Failed to create storage directory.',
  '文件路径异常': 'Invalid file path.',
  '读取文件失败': 'Failed to read file.',
  '写入文件失败': 'Failed to write file.',
  '保存文件失败': 'Failed to save file.',
  '关闭文件失败': 'Failed to close file.',
  '生成分享链接失败': 'Failed to create share link.',
  '撤销分享失败': 'Failed to revoke share.',
  '分享不存在': 'Share not found.',
  '空间容量不足': 'Space storage is full.',
  '仅附件支持调整保留时间': 'Only attachments support retention changes.',
  '延长天数不能超过 3650 天': 'Cannot extend by more than 3650 days.',
  '无效的保留天数': 'Invalid retention days.',
  '需要管理员权限': 'Admin permission required.',
  '空间不存在': 'Space not found.',
  '无效的容量上限': 'Invalid storage quota.',
  '无效的邀请有效期': 'Invalid invite TTL.',
  '无效的空间名称': 'Invalid space name.',
  '创建邀请失败': 'Failed to create invite.',
  '无效的邀请 ID': 'Invalid invite ID.',
  '撤销失败': 'Failed to revoke.',
  '邀请不存在': 'Invite not found.',
  '默认空间不可停用': 'The default space cannot be suspended.',
  '无法调整排序': 'Unable to reorder.',
  unauthorized: 'Please sign in again.',
};

function normalizeLang(lang) {
  return lang === 'zh' || lang === 'en' ? lang : '';
}

function detectInitialLang() {
  try {
    const saved = normalizeLang(localStorage.getItem(LANG_KEY));
    if (saved) return saved;
  } catch {}
  const language = typeof navigator !== 'undefined' ? (navigator.language || '') : '';
  return language.toLowerCase().startsWith('zh') ? 'zh' : 'en';
}

let currentLang = detectInitialLang();

export function getLang() {
  return currentLang;
}

export function setLang(lang) {
  const next = normalizeLang(lang);
  if (!next) return currentLang;
  currentLang = next;
  try {
    localStorage.setItem(LANG_KEY, next);
  } catch {}
  if (typeof document !== 'undefined') {
    document.documentElement.lang = next === 'zh' ? 'zh-CN' : 'en';
  }
  return currentLang;
}

export function toggleLang() {
  return setLang(currentLang === 'zh' ? 'en' : 'zh');
}

export function t(key, vars = {}) {
  const dict = STRINGS[currentLang] || STRINGS.zh;
  const template = Object.prototype.hasOwnProperty.call(dict, key)
    ? dict[key]
    : Object.prototype.hasOwnProperty.call(STRINGS.zh, key)
      ? STRINGS.zh[key]
      : key;
  return String(template).replace(/\{(\w+)\}/g, (match, name) =>
    Object.prototype.hasOwnProperty.call(vars, name) && vars[name] !== undefined
      ? String(vars[name])
      : match
  );
}

export function localizeError(message) {
  if (!message) return '';
  if (message === 'space changed') return t('spaceChanged');
  if (message === 'request still in progress') {
    return currentLang !== 'en' ? '请求仍在处理中，请稍后重试' : message;
  }
  if (currentLang !== 'en') return message;
  if (SERVER_ERROR_TRANSLATIONS[message]) return SERVER_ERROR_TRANSLATIONS[message];
  let match = message.match(/^单次上传超过 (\d+) MB 限制$/);
  if (match) return `Upload exceeds the ${match[1]} MB limit.`;
  match = message.match(/^单次上传总大小超过 (\d+) MB 限制$/);
  if (match) return `Total upload exceeds the ${match[1]} MB limit.`;
  match = message.match(/^(?:单个)?文件超过 (\d+) MB 限制$/);
  if (match) return `File exceeds the ${match[1]} MB limit.`;
  return message;
}

export function applyStaticI18n() {
  if (typeof document === 'undefined') return;
  document.documentElement.lang = currentLang === 'zh' ? 'zh-CN' : 'en';

  document.querySelectorAll('[data-i18n]').forEach((el) => {
    const key = el.getAttribute('data-i18n');
    if (key) el.textContent = t(key);
  });
  document.querySelectorAll('[data-i18n-placeholder]').forEach((el) => {
    const key = el.getAttribute('data-i18n-placeholder');
    if (key) el.setAttribute('placeholder', t(key));
  });
  document.querySelectorAll('[data-i18n-title]').forEach((el) => {
    const key = el.getAttribute('data-i18n-title');
    if (key) el.setAttribute('title', t(key));
  });
  document.querySelectorAll('[data-i18n-aria-label]').forEach((el) => {
    const key = el.getAttribute('data-i18n-aria-label');
    if (key) el.setAttribute('aria-label', t(key));
  });

  const toggle = document.getElementById('lang-toggle');
  if (toggle) {
    toggle.textContent = currentLang === 'zh' ? 'EN' : '中';
    const label = t('switchLanguage');
    toggle.setAttribute('title', label);
    toggle.setAttribute('aria-label', label);
  }
}
