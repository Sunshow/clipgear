import type { AppConfig } from '../types/models'

export type HostPlatform = 'darwin' | 'windows' | 'linux'

let platformOverride: HostPlatform | null = null

export function setPlatformOverrideForTest(platform: HostPlatform | null): void {
  platformOverride = platform
}

declare global {
  interface Window {
    __CLIPGEAR_PLATFORM__?: string
  }
}

export function detectHostPlatform(): HostPlatform {
  if (platformOverride) {
    return platformOverride
  }
  if (typeof window !== 'undefined' && window.__CLIPGEAR_PLATFORM__) {
    const injected = window.__CLIPGEAR_PLATFORM__.trim().toLowerCase()
    if (injected === 'linux' || injected === 'windows' || injected === 'darwin') {
      return injected
    }
  }
  if (typeof navigator === 'undefined') {
    return 'darwin'
  }
  const ua = navigator.userAgent || ''
  if (/\bjsdom\//i.test(ua)) {
    return 'darwin'
  }
  if (/Windows NT/i.test(ua)) {
    return 'windows'
  }
  const navPlatform = navigator.platform || ''
  if (
    !/\bAndroid\b/i.test(ua) &&
    (/\b(Linux|Ubuntu|Debian|Fedora|Arch|X11|Wayland)\b/i.test(ua) ||
      /\bLinux\b/i.test(navPlatform))
  ) {
    return 'linux'
  }
  return 'darwin'
}

export function isWindowsPlatform(): boolean {
  return detectHostPlatform() === 'windows'
}

export function isLinuxPlatform(): boolean {
  return detectHostPlatform() === 'linux'
}

export function isMacPlatform(): boolean {
  return detectHostPlatform() === 'darwin'
}

export function isDesktopCtrlPlatform(): boolean {
  return detectHostPlatform() !== 'darwin'
}

function resolvePlatformArg(arg?: HostPlatform | boolean): HostPlatform {
  if (typeof arg === 'string') {
    return arg
  }
  if (typeof arg === 'boolean') {
    return arg ? 'windows' : 'darwin'
  }
  return detectHostPlatform()
}

export function isPrimaryModifierOnly(
  e: KeyboardEvent,
  platformOrIsWin?: HostPlatform | boolean,
): boolean {
  const plat = resolvePlatformArg(platformOrIsWin)
  if (plat !== 'darwin') {
    return Boolean(e.ctrlKey) && !e.metaKey && !e.altKey && !e.shiftKey
  }
  return Boolean(e.metaKey) && !e.ctrlKey && !e.altKey && !e.shiftKey
}

export type CoreShortcutField =
  | 'globalShortcut'
  | 'quickPhraseShortcut'
  | 'scratchpadShortcut'
  | 'screenshotShortcut'
  | 'colorPickerShortcut'
  | 'keepAwakeShortcut'
  | 'plainPasteShortcut'
  | 'prevTabShortcut'
  | 'nextTabShortcut'

export type WindowShortcutField =
  | 'winMinimizeAllShortcut'
  | 'winMaximizeShortcut'
  | 'winCenterShortcut'
  | 'winPrevMonitorShortcut'
  | 'winNextMonitorShortcut'
  | 'winLeftHalfShortcut'
  | 'winRightHalfShortcut'
  | 'winTopHalfShortcut'
  | 'winBottomHalfShortcut'
  | 'winTopLeftShortcut'
  | 'winTopRightShortcut'
  | 'winBottomLeftShortcut'
  | 'winBottomRightShortcut'

export type ShortcutField = CoreShortcutField | WindowShortcutField

export const CORE_SHORTCUT_FIELDS: readonly CoreShortcutField[] = [
  'globalShortcut',
  'quickPhraseShortcut',
  'scratchpadShortcut',
  'screenshotShortcut',
  'colorPickerShortcut',
  'keepAwakeShortcut',
  'plainPasteShortcut',
  'prevTabShortcut',
  'nextTabShortcut',
]

export const WINDOW_SHORTCUT_FIELDS: readonly WindowShortcutField[] = [
  'winMinimizeAllShortcut',
  'winMaximizeShortcut',
  'winCenterShortcut',
  'winPrevMonitorShortcut',
  'winNextMonitorShortcut',
  'winLeftHalfShortcut',
  'winRightHalfShortcut',
  'winTopHalfShortcut',
  'winBottomHalfShortcut',
  'winTopLeftShortcut',
  'winTopRightShortcut',
  'winBottomLeftShortcut',
  'winBottomRightShortcut',
]

export const SIZEUP_PRESET_SHORTCUTS: Record<WindowShortcutField, string> = {
  winMinimizeAllShortcut: 'Ctrl+Alt+Super+D',
  winMaximizeShortcut: 'Ctrl+Alt+Super+M',
  winCenterShortcut: 'Ctrl+Alt+Super+C',
  winPrevMonitorShortcut: 'Ctrl+Alt+ArrowLeft',
  winNextMonitorShortcut: 'Ctrl+Alt+ArrowRight',
  winLeftHalfShortcut: 'Ctrl+Alt+Super+ArrowLeft',
  winRightHalfShortcut: 'Ctrl+Alt+Super+ArrowRight',
  winTopHalfShortcut: 'Ctrl+Alt+Super+ArrowUp',
  winBottomHalfShortcut: 'Ctrl+Alt+Super+ArrowDown',
  winTopLeftShortcut: 'Ctrl+Alt+Shift+ArrowLeft',
  winTopRightShortcut: 'Ctrl+Alt+Shift+ArrowUp',
  winBottomLeftShortcut: 'Ctrl+Alt+Shift+ArrowDown',
  winBottomRightShortcut: 'Ctrl+Alt+Shift+ArrowRight',
}

const EMPTY_WINDOW_SHORTCUTS: Record<WindowShortcutField, string> = {
  winMinimizeAllShortcut: '',
  winMaximizeShortcut: '',
  winCenterShortcut: '',
  winPrevMonitorShortcut: '',
  winNextMonitorShortcut: '',
  winLeftHalfShortcut: '',
  winRightHalfShortcut: '',
  winTopHalfShortcut: '',
  winBottomHalfShortcut: '',
  winTopLeftShortcut: '',
  winTopRightShortcut: '',
  winBottomLeftShortcut: '',
  winBottomRightShortcut: '',
}

export const DEFAULT_SHORTCUTS: Record<ShortcutField, string> = {
  globalShortcut: 'Shift+Super+V',
  quickPhraseShortcut: 'Shift+Super+K',
  scratchpadShortcut: '',
  screenshotShortcut: '',
  colorPickerShortcut: '',
  keepAwakeShortcut: '',
  plainPasteShortcut: 'Super+Enter',
  prevTabShortcut: 'Shift+Super+[',
  nextTabShortcut: 'Shift+Super+]',
  ...EMPTY_WINDOW_SHORTCUTS,
}

export const WINDOWS_DEFAULT_SHORTCUTS: Record<ShortcutField, string> = {
  globalShortcut: 'Alt+Shift+V',
  quickPhraseShortcut: 'Alt+Shift+K',
  scratchpadShortcut: '',
  screenshotShortcut: '',
  colorPickerShortcut: '',
  keepAwakeShortcut: '',
  plainPasteShortcut: 'Ctrl+Enter',
  prevTabShortcut: 'Ctrl+Shift+[',
  nextTabShortcut: 'Ctrl+Shift+]',
  ...EMPTY_WINDOW_SHORTCUTS,
}

export const LINUX_DEFAULT_SHORTCUTS: Record<ShortcutField, string> = {
  ...WINDOWS_DEFAULT_SHORTCUTS,
}

export function getDefaultShortcuts(
  platformOrIsWin?: HostPlatform | boolean,
): Record<ShortcutField, string> {
  const plat = resolvePlatformArg(platformOrIsWin)
  if (plat === 'windows') return WINDOWS_DEFAULT_SHORTCUTS
  if (plat === 'linux') return LINUX_DEFAULT_SHORTCUTS
  return DEFAULT_SHORTCUTS
}

export const SHORTCUT_FIELD_LABELS: Record<ShortcutField, string> = {
  globalShortcut: '全局唤起弹窗',
  quickPhraseShortcut: '快捷短语面板',
  scratchpadShortcut: '随手记面板',
  screenshotShortcut: '全局截图',
  colorPickerShortcut: '屏幕取色',
  keepAwakeShortcut: '切换阻止休眠',
  plainPasteShortcut: '纯文本粘贴',
  prevTabShortcut: '切换到左侧标签',
  nextTabShortcut: '切换到右侧标签',
  winMinimizeAllShortcut: '最小化全部窗口 / 恢复',
  winMaximizeShortcut: '最大化当前窗口',
  winCenterShortcut: '居中当前窗口',
  winPrevMonitorShortcut: '移至上一屏幕',
  winNextMonitorShortcut: '移至下一屏幕',
  winLeftHalfShortcut: '窗口左半屏',
  winRightHalfShortcut: '窗口右半屏',
  winTopHalfShortcut: '窗口上半屏',
  winBottomHalfShortcut: '窗口下半屏',
  winTopLeftShortcut: '窗口左上角',
  winTopRightShortcut: '窗口右上角',
  winBottomLeftShortcut: '窗口左下角',
  winBottomRightShortcut: '窗口右下角',
}

const CODE_KEY_MAP: Record<string, string> = {
  Space: 'Space',
  Enter: 'Enter',
  NumpadEnter: 'Enter',
  Tab: 'Tab',
  Backspace: 'Backspace',
  Delete: 'Delete',
  BracketLeft: '[',
  BracketRight: ']',
  Backslash: '\\',
  Semicolon: ';',
  Quote: "'",
  Comma: ',',
  Period: '.',
  Slash: '/',
  Minus: '-',
  Equal: '=',
  Backquote: '`',
  ArrowUp: 'ArrowUp',
  ArrowDown: 'ArrowDown',
  ArrowLeft: 'ArrowLeft',
  ArrowRight: 'ArrowRight',
  Home: 'Home',
  End: 'End',
  PageUp: 'PageUp',
  PageDown: 'PageDown',
}

const SHIFTED_KEY_FALLBACK: Record<string, string> = {
  '{': '[',
  '}': ']',
  '|': '\\',
  ':': ';',
  '"': "'",
  '<': ',',
  '>': '.',
  '?': '/',
  '_': '-',
  '+': '=',
  '~': '`',
  '!': '1',
  '@': '2',
  '#': '3',
  $: '4',
  '%': '5',
  '^': '6',
  '&': '7',
  '*': '8',
  '(': '9',
  ')': '0',
}

const NAMED_KEY_CANONICAL: Record<string, string> = {
  enter: 'Enter',
  return: 'Enter',
  space: 'Space',
  tab: 'Tab',
  backspace: 'Backspace',
  delete: 'Delete',
  escape: 'Escape',
  esc: 'Escape',
  home: 'Home',
  end: 'End',
  arrowup: 'ArrowUp',
  up: 'ArrowUp',
  arrowdown: 'ArrowDown',
  down: 'ArrowDown',
  arrowleft: 'ArrowLeft',
  left: 'ArrowLeft',
  arrowright: 'ArrowRight',
  right: 'ArrowRight',
  pageup: 'PageUp',
  'page up': 'PageUp',
  pagedown: 'PageDown',
  'page down': 'PageDown',
}

const RESERVED_SYSTEM_SHORTCUTS_MAC: Record<string, string> = {
  'Super+Q': '退出应用',
  'Super+,': '打开偏好设置',
}

const RESERVED_POPUP_SHORTCUTS_MAC: Record<string, string> = {
  'Super+O': '打开链接或文件',
  'Super+Y': '预览 / 编辑',
  'Super+P': '置顶 / 取消置顶',
  'Super+D': '收藏 / 取消收藏',
  'Super+Backspace': '删除记录',
  'Super+F': '聚焦搜索框',
  'Super+1': '快速粘贴第 1 项',
  'Super+2': '快速粘贴第 2 项',
  'Super+3': '快速粘贴第 3 项',
  'Super+4': '快速粘贴第 4 项',
  'Super+5': '快速粘贴第 5 项',
  'Super+6': '快速粘贴第 6 项',
  'Super+7': '快速粘贴第 7 项',
  'Super+8': '快速粘贴第 8 项',
  'Super+9': '快速粘贴第 9 项',
}

const RESERVED_SYSTEM_SHORTCUTS_WIN: Record<string, string> = {
  'Ctrl+Q': '退出应用',
  'Ctrl+,': '打开偏好设置',
  'Super+V': 'Windows 系统剪贴板历史',
}

const RESERVED_SYSTEM_SHORTCUTS_LINUX: Record<string, string> = {
  'Ctrl+Q': '退出应用',
  'Ctrl+,': '打开偏好设置',
}

const RESERVED_POPUP_SHORTCUTS_WIN: Record<string, string> = {
  'Ctrl+O': '打开链接或文件',
  'Ctrl+Y': '预览 / 编辑',
  'Ctrl+P': '置顶 / 取消置顶',
  'Ctrl+D': '收藏 / 取消收藏',
  'Ctrl+Backspace': '删除记录',
  'Ctrl+Delete': '删除记录',
  'Ctrl+F': '聚焦搜索框',
  'Ctrl+1': '快速粘贴第 1 项',
  'Ctrl+2': '快速粘贴第 2 项',
  'Ctrl+3': '快速粘贴第 3 项',
  'Ctrl+4': '快速粘贴第 4 项',
  'Ctrl+5': '快速粘贴第 5 项',
  'Ctrl+6': '快速粘贴第 6 项',
  'Ctrl+7': '快速粘贴第 7 项',
  'Ctrl+8': '快速粘贴第 8 项',
  'Ctrl+9': '快速粘贴第 9 项',
}

const FUNCTION_KEY_RE = /^F([1-9]|1\d|20)$/i

export function normalizeKeyToken(rawKey: string): string {
  if (rawKey === ' ') return 'Space'
  const trimmed = rawKey.trim()
  if (!trimmed) return ''
  const named = NAMED_KEY_CANONICAL[trimmed.toLowerCase()]
  if (named) return named
  if (SHIFTED_KEY_FALLBACK[trimmed]) return SHIFTED_KEY_FALLBACK[trimmed]
  if (FUNCTION_KEY_RE.test(trimmed)) return trimmed.toUpperCase()
  if (trimmed.length === 1) return trimmed.toUpperCase()
  return trimmed
}

export function extractMainKey(e: KeyboardEvent): string {
  const code = e.code || ''
  if (code.startsWith('Key') && code.length === 4) {
    return code.slice(3).toUpperCase()
  }
  if (code.startsWith('Digit') && code.length === 6) {
    return code.slice(5)
  }
  if (CODE_KEY_MAP[code]) {
    return CODE_KEY_MAP[code]
  }
  if (FUNCTION_KEY_RE.test(code)) {
    return code.toUpperCase()
  }
  return normalizeKeyToken(e.key || '')
}

export function recordShortcutFromEvent(e: KeyboardEvent): string | null {
  if (['Meta', 'Shift', 'Alt', 'Control', 'CapsLock'].includes(e.key)) {
    return null
  }
  const parts: string[] = []
  if (e.ctrlKey) parts.push('Ctrl')
  if (e.altKey) parts.push('Alt')
  if (e.shiftKey) parts.push('Shift')
  if (e.metaKey) parts.push('Super')

  const mainKey = extractMainKey(e)
  if (!mainKey || mainKey === 'Dead' || mainKey === 'Unidentified' || mainKey === 'Escape') {
    return null
  }
  if (parts.length === 0 && !FUNCTION_KEY_RE.test(mainKey)) {
    return null
  }
  parts.push(mainKey)
  return parts.join('+')
}

export interface ParsedShortcut {
  ctrl: boolean
  alt: boolean
  shift: boolean
  superKey: boolean
  key: string
}

export function parseShortcut(raw: string | undefined | null): ParsedShortcut | null {
  const trimmed = (raw ?? '').trim()
  if (!trimmed) return null
  const endsWithPlusKey = trimmed.endsWith('++') || trimmed === '+'
  const modPart = endsWithPlusKey
    ? trimmed.slice(0, Math.max(0, trimmed.length - 2))
    : trimmed
  const tokens = endsWithPlusKey
    ? [...(modPart ? modPart.split('+') : []), '=']
    : trimmed.split('+')
  let ctrl = false
  let alt = false
  let shift = false
  let superKey = false

  for (let i = 0; i < tokens.length - 1; i++) {
    const mod = tokens[i].trim().toLowerCase()
    if (mod === 'ctrl' || mod === 'control') ctrl = true
    else if (mod === 'alt' || mod === 'option' || mod === 'optionoralt') alt = true
    else if (mod === 'shift') shift = true
    else if (
      mod === 'super' ||
      mod === 'cmd' ||
      mod === 'command' ||
      mod === 'cmdorctrl' ||
      mod === 'win'
    ) {
      superKey = true
    } else {
      return null
    }
  }

  const key = normalizeKeyToken(tokens[tokens.length - 1])
  if (!key) return null
  return { ctrl, alt, shift, superKey, key }
}

export function canonicalizeShortcut(raw: string | undefined | null): string {
  const parsed = parseShortcut(raw)
  if (!parsed) return ''
  const parts: string[] = []
  if (parsed.ctrl) parts.push('Ctrl')
  if (parsed.alt) parts.push('Alt')
  if (parsed.shift) parts.push('Shift')
  if (parsed.superKey) parts.push('Super')
  parts.push(parsed.key)
  return parts.join('+')
}

export function matchesShortcut(
  e: KeyboardEvent,
  shortcut: string | undefined | null,
): boolean {
  const parsed = parseShortcut(shortcut)
  if (!parsed) return false
  if (
    Boolean(e.ctrlKey) !== parsed.ctrl ||
    Boolean(e.altKey) !== parsed.alt ||
    Boolean(e.shiftKey) !== parsed.shift ||
    Boolean(e.metaKey) !== parsed.superKey
  ) {
    return false
  }
  return extractMainKey(e) === parsed.key
}

const KEY_DISPLAY_MAP_MAC: Record<string, string> = {
  Enter: '↩',
  Backspace: '⌫',
  Delete: '⌦',
  Tab: '⇥',
  Escape: '⎋',
  ArrowUp: '↑',
  ArrowDown: '↓',
  ArrowLeft: '←',
  ArrowRight: '→',
  Space: 'Space',
}

const KEY_DISPLAY_MAP_WIN: Record<string, string> = {
  Enter: 'Enter',
  Backspace: 'Backspace',
  Delete: 'Del',
  Tab: 'Tab',
  Escape: 'Esc',
  ArrowUp: '↑',
  ArrowDown: '↓',
  ArrowLeft: '←',
  ArrowRight: '→',
  Space: 'Space',
}

export function formatShortcutDisplay(
  shortcut: string | undefined | null,
  platformOrIsWin?: HostPlatform | boolean,
): string {
  const parsed = parseShortcut(shortcut)
  if (!parsed) return ''
  const plat = resolvePlatformArg(platformOrIsWin)
  if (plat !== 'darwin') {
    const tokens: string[] = []
    if (parsed.ctrl) tokens.push('Ctrl')
    if (parsed.alt) tokens.push('Alt')
    if (parsed.shift) tokens.push('Shift')
    if (parsed.superKey) tokens.push(plat === 'linux' ? 'Super' : 'Win')
    tokens.push(KEY_DISPLAY_MAP_WIN[parsed.key] ?? parsed.key)
    return tokens.join('+')
  }
  let out = ''
  if (parsed.ctrl) out += '⌃'
  if (parsed.alt) out += '⌥'
  if (parsed.shift) out += '⇧'
  if (parsed.superKey) out += '⌘'
  out += KEY_DISPLAY_MAP_MAC[parsed.key] ?? parsed.key
  return out
}

export const POPUP_SCOPED_SHORTCUT_FIELDS: ReadonlySet<ShortcutField> = new Set([
  'plainPasteShortcut',
  'prevTabShortcut',
  'nextTabShortcut',
])

export function isPopupScopedShortcutField(field: ShortcutField): boolean {
  return POPUP_SCOPED_SHORTCUT_FIELDS.has(field)
}

export const PORTAL_SHORTCUT_IDS: Partial<Record<ShortcutField, string>> = {
  globalShortcut: 'toggle_popup',
  quickPhraseShortcut: 'quick_phrases',
  scratchpadShortcut: 'scratchpad',
  screenshotShortcut: 'screenshot',
  colorPickerShortcut: 'color_picker',
  keepAwakeShortcut: 'keep_awake',
  winMinimizeAllShortcut: 'win_minimize_all',
  winMaximizeShortcut: 'win_maximize',
  winCenterShortcut: 'win_center',
  winPrevMonitorShortcut: 'win_prev_monitor',
  winNextMonitorShortcut: 'win_next_monitor',
  winLeftHalfShortcut: 'win_left_half',
  winRightHalfShortcut: 'win_right_half',
  winTopHalfShortcut: 'win_top_half',
  winBottomHalfShortcut: 'win_bottom_half',
  winTopLeftShortcut: 'win_top_left',
  winTopRightShortcut: 'win_top_right',
  winBottomLeftShortcut: 'win_bottom_left',
  winBottomRightShortcut: 'win_bottom_right',
}

const ALL_SHORTCUT_FIELDS: readonly ShortcutField[] = [
  ...CORE_SHORTCUT_FIELDS,
  ...WINDOW_SHORTCUT_FIELDS,
]

export function isWindowShortcutField(field: ShortcutField): field is WindowShortcutField {
  return (WINDOW_SHORTCUT_FIELDS as readonly string[]).includes(field)
}

export function validateShortcutCandidate(
  field: ShortcutField,
  candidate: string,
  currentCfg: Partial<Pick<AppConfig, ShortcutField>>,
  platformOrIsWin?: HostPlatform | boolean,
): string | null {
  const canonical = canonicalizeShortcut(candidate)
  if (!canonical) return null

  const plat = resolvePlatformArg(platformOrIsWin)
  const sysMap =
    plat === 'windows'
      ? RESERVED_SYSTEM_SHORTCUTS_WIN
      : plat === 'linux'
        ? RESERVED_SYSTEM_SHORTCUTS_LINUX
        : RESERVED_SYSTEM_SHORTCUTS_MAC
  const popupMap = plat !== 'darwin' ? RESERVED_POPUP_SHORTCUTS_WIN : RESERVED_POPUP_SHORTCUTS_MAC

  const sysReserved = sysMap[canonical]
  if (sysReserved) {
    return `快捷键 ${formatShortcutDisplay(canonical, plat)} 已被系统功能「${sysReserved}」保留`
  }

  if (POPUP_SCOPED_SHORTCUT_FIELDS.has(field)) {
    const popupReserved = popupMap[canonical]
    if (popupReserved) {
      return `快捷键 ${formatShortcutDisplay(canonical, plat)} 已被弹窗内置功能「${popupReserved}」占用`
    }
  }

  for (const other of ALL_SHORTCUT_FIELDS) {
    if (other === field) continue
    if (canonicalizeShortcut(currentCfg[other]) === canonical) {
      return `快捷键冲突：「${SHORTCUT_FIELD_LABELS[other]}」已使用 ${formatShortcutDisplay(canonical, plat)}`
    }
  }

  return null
}

export function withDefaultShortcuts<T extends Partial<AppConfig>>(
  raw: T,
  platformOrIsWin?: HostPlatform | boolean,
): T & Required<Pick<AppConfig, ShortcutField>> {
  const defaults = getDefaultShortcuts(platformOrIsWin)
  const merged: Record<string, unknown> = { ...raw }
  for (const field of ALL_SHORTCUT_FIELDS) {
    if (raw[field] === undefined) {
      merged[field] = defaults[field]
    }
  }
  return merged as T & Required<Pick<AppConfig, ShortcutField>>
}

export function extractDigitSlotNum(e: KeyboardEvent): number | null {
  const code = e.code || ''
  if (code.startsWith('Digit') && code.length === 6) {
    const d = Number(code.slice(5))
    if (Number.isInteger(d) && d >= 0 && d <= 9) {
      return d === 0 ? 10 : d
    }
  }
  if (code.startsWith('Numpad') && code.length === 7) {
    const d = Number(code.slice(6))
    if (Number.isInteger(d) && d >= 0 && d <= 9) {
      return d === 0 ? 10 : d
    }
  }
  if (!code && e.key && e.key.length === 1 && e.key >= '0' && e.key <= '9') {
    const d = Number(e.key)
    return d === 0 ? 10 : d
  }
  return null
}

export function isOptionOnlyModifier(e: KeyboardEvent): boolean {
  return Boolean(e.altKey) && !e.metaKey && !e.ctrlKey && !e.shiftKey
}

export function matchesPhraseGroupSwitch(
  e: KeyboardEvent,
  quickPhraseShortcut: string | undefined | null,
  _platformOrIsWin?: HostPlatform | boolean,
): number | null {
  const slotNum = extractDigitSlotNum(e)
  if (slotNum === null || slotNum < 1 || slotNum > 9) {
    return null
  }
  const isCtrlOnly = Boolean(e.ctrlKey) && !e.metaKey && !e.altKey && !e.shiftKey
  if (!isCtrlOnly) {
    return null
  }
  // 若用户将唤起热键本身设为了单修饰键 Ctrl+<Key>，则让位给未松手连按发送，避免切组冲突
  const parsed = parseShortcut(quickPhraseShortcut)
  if (parsed && parsed.ctrl && !parsed.alt && !parsed.shift && !parsed.superKey) {
    return null
  }
  return slotNum
}

export interface PhraseSlotKeyAction {
  slotNum: number
  autoSubmit: boolean
}

export function resolvePhraseSlotKeyAction(
  e: KeyboardEvent,
  quickPhraseShortcut: string | undefined | null,
  platformOrIsWin?: HostPlatform | boolean,
): PhraseSlotKeyAction | null {
  const plat = resolvePlatformArg(platformOrIsWin)
  const slotNum = extractDigitSlotNum(e)
  if (slotNum === null) {
    return null
  }
  if (matchesPhraseGroupSwitch(e, quickPhraseShortcut, plat) !== null) {
    return null
  }
  // 单纯按住 Option/Alt + 数字 固定为「仅粘贴不回车」
  if (isOptionOnlyModifier(e)) {
    return { slotNum, autoSubmit: false }
  }
  // 裸按数字 1~0 或仅残留 Shift + 数字 1~0：粘贴 + 自动回车
  if (!e.metaKey && !e.ctrlKey && !e.altKey) {
    return { slotNum, autoSubmit: true }
  }
  // macOS 上按 ⌘ + 1~0 与主剪贴板面板肌肉记忆一致，直接触发对应槽位发送
  if (plat === 'darwin' && isPrimaryModifierOnly(e, 'darwin')) {
    return { slotNum, autoSubmit: true }
  }
  // 兼容用户按下唤起热键（如 ⇧⌘K 或 Alt+Shift+K）后手指尚未完全松开修饰键就立即按 1~0 的连贯操作
  const parsed = parseShortcut(quickPhraseShortcut)
  if (parsed && (parsed.ctrl || parsed.alt || parsed.shift || parsed.superKey)) {
    const withinInvocationMods =
      (!e.ctrlKey || parsed.ctrl) &&
      (!e.altKey || parsed.alt) &&
      (!e.shiftKey || parsed.shift) &&
      (!e.metaKey || parsed.superKey)
    if (withinInvocationMods) {
      return { slotNum, autoSubmit: true }
    }
  }
  return null
}
