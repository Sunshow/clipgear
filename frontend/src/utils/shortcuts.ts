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
  del: 'Delete',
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

const FUNCTION_KEY_RE = /^F([1-9]|1\d|2[0-4])$/i

export type ModifierSide = 'none' | 'any' | 'left' | 'right' | 'both'
export type ModifierFamily = 'ctrl' | 'alt' | 'shift' | 'super' | 'fn'
export type ShortcutTriggerKind = 'combo' | 'double_tap' | 'single_fn'

export interface HeldModifierState {
  leftCtrl?: boolean
  rightCtrl?: boolean
  leftAlt?: boolean
  rightAlt?: boolean
  leftShift?: boolean
  rightShift?: boolean
  leftSuper?: boolean
  rightSuper?: boolean
}

function mergeModifierSide(cur: ModifierSide, next: ModifierSide): ModifierSide {
  if (next === 'none') return cur
  if (cur === 'none') return next
  if (cur === 'any' || next === 'any') return 'any'
  if (cur === next) return cur
  return 'both'
}

function sidesOverlap(a: ModifierSide, b: ModifierSide): boolean {
  if (a === 'none' || b === 'none') return a === b
  if (a === 'any' || b === 'any') return true
  return a === b
}

function parseModifierToken(raw: string): { family: ModifierFamily; side: ModifierSide } | null {
  switch (raw.trim().toLowerCase()) {
    case 'ctrl':
    case 'control':
      return { family: 'ctrl', side: 'any' }
    case 'leftctrl':
    case 'leftcontrol':
    case 'lctrl':
    case 'controlleft':
      return { family: 'ctrl', side: 'left' }
    case 'rightctrl':
    case 'rightcontrol':
    case 'rctrl':
    case 'controlright':
      return { family: 'ctrl', side: 'right' }

    case 'alt':
    case 'option':
    case 'optionoralt':
      return { family: 'alt', side: 'any' }
    case 'leftalt':
    case 'leftoption':
    case 'lalt':
    case 'loption':
    case 'altleft':
      return { family: 'alt', side: 'left' }
    case 'rightalt':
    case 'rightoption':
    case 'ralt':
    case 'roption':
    case 'altright':
      return { family: 'alt', side: 'right' }

    case 'shift':
      return { family: 'shift', side: 'any' }
    case 'leftshift':
    case 'lshift':
    case 'shiftleft':
      return { family: 'shift', side: 'left' }
    case 'rightshift':
    case 'rshift':
    case 'shiftright':
      return { family: 'shift', side: 'right' }

    case 'super':
    case 'cmd':
    case 'command':
    case 'cmdorctrl':
    case 'win':
    case 'meta':
      return { family: 'super', side: 'any' }
    case 'leftsuper':
    case 'leftcmd':
    case 'leftcommand':
    case 'leftwin':
    case 'leftmeta':
    case 'lcmd':
    case 'lwin':
    case 'lsuper':
    case 'metaleft':
      return { family: 'super', side: 'left' }
    case 'rightsuper':
    case 'rightcmd':
    case 'rightcommand':
    case 'rightwin':
    case 'rightmeta':
    case 'rcmd':
    case 'rwin':
    case 'rsuper':
    case 'metaright':
      return { family: 'super', side: 'right' }

    case 'fn':
    case 'globe':
      return { family: 'fn', side: 'any' }
    default:
      return null
  }
}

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

export function extractPhysicalModifierToken(e: KeyboardEvent): string | null {
  const code = e.code || ''
  switch (code) {
    case 'ControlLeft':
      return 'LeftCtrl'
    case 'ControlRight':
      return 'RightCtrl'
    case 'AltLeft':
      return 'LeftAlt'
    case 'AltRight':
      return 'RightAlt'
    case 'ShiftLeft':
      return 'LeftShift'
    case 'ShiftRight':
      return 'RightShift'
    case 'MetaLeft':
    case 'OSLeft':
      return 'LeftSuper'
    case 'MetaRight':
    case 'OSRight':
      return 'RightSuper'
    case 'Fn':
      return 'Fn'
  }
  const key = e.key || ''
  const loc = e.location || 0
  if (key === 'Control') return loc === 1 ? 'LeftCtrl' : loc === 2 ? 'RightCtrl' : 'Ctrl'
  if (key === 'Alt' || key === 'AltGraph') {
    return loc === 1 ? 'LeftAlt' : loc === 2 || key === 'AltGraph' ? 'RightAlt' : 'Alt'
  }
  if (key === 'Shift') return loc === 1 ? 'LeftShift' : loc === 2 ? 'RightShift' : 'Shift'
  if (key === 'Meta' || key === 'OS' || key === 'Super') {
    return loc === 1 ? 'LeftSuper' : loc === 2 ? 'RightSuper' : 'Super'
  }
  if (key === 'Fn') return 'Fn'
  return null
}

// Lightweight global physical modifier side tracker for popup-scoped matchesShortcut calls
const globalHeldSides: Required<HeldModifierState> = {
  leftCtrl: false,
  rightCtrl: false,
  leftAlt: false,
  rightAlt: false,
  leftShift: false,
  rightShift: false,
  leftSuper: false,
  rightSuper: false,
}

let globalSideListenerInstalled = false

export function resetGlobalHeldModifiersForTest(): void {
  globalHeldSides.leftCtrl = false
  globalHeldSides.rightCtrl = false
  globalHeldSides.leftAlt = false
  globalHeldSides.rightAlt = false
  globalHeldSides.leftShift = false
  globalHeldSides.rightShift = false
  globalHeldSides.leftSuper = false
  globalHeldSides.rightSuper = false
}

function updateHeldSideToken(state: Required<HeldModifierState>, tok: string, down: boolean): void {
  switch (tok) {
    case 'LeftCtrl':
      state.leftCtrl = down
      break
    case 'RightCtrl':
      state.rightCtrl = down
      break
    case 'LeftAlt':
      state.leftAlt = down
      break
    case 'RightAlt':
      state.rightAlt = down
      break
    case 'LeftShift':
      state.leftShift = down
      break
    case 'RightShift':
      state.rightShift = down
      break
    case 'LeftSuper':
      state.leftSuper = down
      break
    case 'RightSuper':
      state.rightSuper = down
      break
  }
}

function pruneHeldStateFromEventFlags(state: Required<HeldModifierState>, e: KeyboardEvent): void {
  if (!e.ctrlKey) {
    state.leftCtrl = false
    state.rightCtrl = false
  }
  if (!e.altKey) {
    state.leftAlt = false
    state.rightAlt = false
  }
  if (!e.shiftKey) {
    state.leftShift = false
    state.rightShift = false
  }
  if (!e.metaKey) {
    state.leftSuper = false
    state.rightSuper = false
  }
}

function ensureGlobalSideTracker(): void {
  if (globalSideListenerInstalled || typeof window === 'undefined') return
  globalSideListenerInstalled = true
  window.addEventListener(
    'keydown',
    (e: KeyboardEvent) => {
      const tok = extractPhysicalModifierToken(e)
      if (tok) {
        updateHeldSideToken(globalHeldSides, tok, true)
      } else {
        pruneHeldStateFromEventFlags(globalHeldSides, e)
      }
    },
    true,
  )
  window.addEventListener(
    'keyup',
    (e: KeyboardEvent) => {
      const tok = extractPhysicalModifierToken(e)
      if (tok) {
        updateHeldSideToken(globalHeldSides, tok, false)
      }
      pruneHeldStateFromEventFlags(globalHeldSides, e)
    },
    true,
  )
  window.addEventListener('blur', () => {
    resetGlobalHeldModifiersForTest()
  })
}

function resolveModifierTokensForRecording(
  flagActive: boolean,
  leftHeld: boolean,
  rightHeld: boolean,
  base: string,
): string[] {
  if (!flagActive) return []
  if (leftHeld && rightHeld) return [`Left${base}`, `Right${base}`]
  if (leftHeld) return [`Left${base}`]
  if (rightHeld) return [`Right${base}`]
  return [base]
}

export function recordShortcutFromEvent(
  e: KeyboardEvent,
  heldSides?: HeldModifierState,
): string | null {
  if (
    ['Meta', 'Shift', 'Alt', 'AltGraph', 'Control', 'CapsLock', 'OS', 'Super', 'Fn'].includes(
      e.key,
    ) ||
    extractPhysicalModifierToken(e) !== null
  ) {
    return null
  }
  const parts: string[] = [
    ...resolveModifierTokensForRecording(
      Boolean(e.ctrlKey),
      Boolean(heldSides?.leftCtrl),
      Boolean(heldSides?.rightCtrl),
      'Ctrl',
    ),
    ...resolveModifierTokensForRecording(
      Boolean(e.altKey),
      Boolean(heldSides?.leftAlt),
      Boolean(heldSides?.rightAlt),
      'Alt',
    ),
    ...resolveModifierTokensForRecording(
      Boolean(e.shiftKey),
      Boolean(heldSides?.leftShift),
      Boolean(heldSides?.rightShift),
      'Shift',
    ),
    ...resolveModifierTokensForRecording(
      Boolean(e.metaKey),
      Boolean(heldSides?.leftSuper),
      Boolean(heldSides?.rightSuper),
      'Super',
    ),
  ]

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
  kind: ShortcutTriggerKind
  ctrl: boolean
  alt: boolean
  shift: boolean
  superKey: boolean
  ctrlSide: ModifierSide
  altSide: ModifierSide
  shiftSide: ModifierSide
  superSide: ModifierSide
  key: string
  tapTarget?: ModifierFamily
  tapSide?: ModifierSide
}

function isDisallowedMainKey(key: string): boolean {
  if (!key) return true
  if (parseModifierToken(key) !== null) return true
  const lower = key.toLowerCase()
  return (
    lower === 'doubletap' ||
    lower === 'double_tap' ||
    lower === 'double-tap' ||
    lower === 'capslock' ||
    lower === 'dead' ||
    lower === 'unidentified'
  )
}

export function parseShortcut(raw: string | undefined | null): ParsedShortcut | null {
  const trimmed = (raw ?? '').trim()
  if (!trimmed) return null

  const lower = trimmed.toLowerCase()
  if (lower === 'fn' || lower === 'globe') {
    return {
      kind: 'single_fn',
      ctrl: false,
      alt: false,
      shift: false,
      superKey: false,
      ctrlSide: 'none',
      altSide: 'none',
      shiftSide: 'none',
      superSide: 'none',
      key: 'Fn',
    }
  }

  const endsWithPlusKey = trimmed.endsWith('++') || trimmed === '+'
  const modPart = endsWithPlusKey ? trimmed.slice(0, Math.max(0, trimmed.length - 2)) : trimmed
  const tokens = endsWithPlusKey
    ? [...(modPart ? modPart.split('+') : []), '=']
    : trimmed.split('+')

  if (tokens.length === 2) {
    const prefix = tokens[0].trim().toLowerCase()
    if (prefix === 'doubletap' || prefix === 'double_tap' || prefix === 'double-tap') {
      const target = parseModifierToken(tokens[1])
      if (!target) return null
      return {
        kind: 'double_tap',
        ctrl: false,
        alt: false,
        shift: false,
        superKey: false,
        ctrlSide: 'none',
        altSide: 'none',
        shiftSide: 'none',
        superSide: 'none',
        key: '',
        tapTarget: target.family,
        tapSide: target.family === 'fn' ? 'any' : target.side,
      }
    }
  }

  let ctrlSide: ModifierSide = 'none'
  let altSide: ModifierSide = 'none'
  let shiftSide: ModifierSide = 'none'
  let superSide: ModifierSide = 'none'

  for (let i = 0; i < tokens.length - 1; i++) {
    const mod = parseModifierToken(tokens[i])
    if (!mod || mod.family === 'fn') return null
    if (mod.family === 'ctrl') ctrlSide = mergeModifierSide(ctrlSide, mod.side)
    else if (mod.family === 'alt') altSide = mergeModifierSide(altSide, mod.side)
    else if (mod.family === 'shift') shiftSide = mergeModifierSide(shiftSide, mod.side)
    else if (mod.family === 'super') superSide = mergeModifierSide(superSide, mod.side)
  }

  const key = normalizeKeyToken(tokens[tokens.length - 1])
  if (isDisallowedMainKey(key)) return null

  const ctrl = ctrlSide !== 'none'
  const alt = altSide !== 'none'
  const shift = shiftSide !== 'none'
  const superKey = superSide !== 'none'
  if (!ctrl && !alt && !shift && !superKey && !FUNCTION_KEY_RE.test(key)) {
    return null
  }

  return {
    kind: 'combo',
    ctrl,
    alt,
    shift,
    superKey,
    ctrlSide,
    altSide,
    shiftSide,
    superSide,
    key,
  }
}

function appendCanonicalSideTokens(parts: string[], base: string, side: ModifierSide): void {
  if (side === 'any') parts.push(base)
  else if (side === 'left') parts.push(`Left${base}`)
  else if (side === 'right') parts.push(`Right${base}`)
  else if (side === 'both') parts.push(`Left${base}`, `Right${base}`)
}

function canonicalSingleSide(base: string, side?: ModifierSide): string {
  if (side === 'left') return `Left${base}`
  if (side === 'right') return `Right${base}`
  return base
}

export function canonicalizeParsedShortcut(parsed: ParsedShortcut | null): string {
  if (!parsed) return ''
  if (parsed.kind === 'single_fn') return 'Fn'
  if (parsed.kind === 'double_tap') {
    switch (parsed.tapTarget) {
      case 'fn':
        return 'DoubleTap+Fn'
      case 'ctrl':
        return `DoubleTap+${canonicalSingleSide('Ctrl', parsed.tapSide)}`
      case 'alt':
        return `DoubleTap+${canonicalSingleSide('Alt', parsed.tapSide)}`
      case 'shift':
        return `DoubleTap+${canonicalSingleSide('Shift', parsed.tapSide)}`
      case 'super':
        return `DoubleTap+${canonicalSingleSide('Super', parsed.tapSide)}`
      default:
        return ''
    }
  }
  const parts: string[] = []
  appendCanonicalSideTokens(parts, 'Ctrl', parsed.ctrlSide)
  appendCanonicalSideTokens(parts, 'Alt', parsed.altSide)
  appendCanonicalSideTokens(parts, 'Shift', parsed.shiftSide)
  appendCanonicalSideTokens(parts, 'Super', parsed.superSide)
  parts.push(parsed.key)
  return parts.join('+')
}

export function canonicalizeShortcut(raw: string | undefined | null): string {
  return canonicalizeParsedShortcut(parseShortcut(raw))
}

export function hasSidedModifiers(raw: string | undefined | null): boolean {
  const p = parseShortcut(raw)
  if (!p) return false
  if (p.kind === 'double_tap') {
    return p.tapTarget !== 'fn' && (p.tapSide === 'left' || p.tapSide === 'right')
  }
  if (p.kind === 'combo') {
    return (
      (p.ctrlSide !== 'none' && p.ctrlSide !== 'any') ||
      (p.altSide !== 'none' && p.altSide !== 'any') ||
      (p.shiftSide !== 'none' && p.shiftSide !== 'any') ||
      (p.superSide !== 'none' && p.superSide !== 'any')
    )
  }
  return false
}

export function isSidedComboShortcut(raw: string | undefined | null): boolean {
  const p = parseShortcut(raw)
  return Boolean(p && p.kind === 'combo' && hasSidedModifiers(raw))
}

export function isFnRelatedShortcut(raw: string | undefined | null): boolean {
  const p = parseShortcut(raw)
  if (!p) return false
  return p.kind === 'single_fn' || (p.kind === 'double_tap' && p.tapTarget === 'fn')
}

export function toGenericShortcut(raw: string | undefined | null): string {
  const p = parseShortcut(raw)
  if (!p) return ''
  if (p.kind === 'double_tap') {
    if (p.tapTarget === 'fn') return 'DoubleTap+Fn'
    return canonicalizeParsedShortcut({ ...p, tapSide: 'any' })
  }
  if (p.kind === 'combo') {
    return canonicalizeParsedShortcut({
      ...p,
      ctrlSide: p.ctrlSide !== 'none' ? 'any' : 'none',
      altSide: p.altSide !== 'none' ? 'any' : 'none',
      shiftSide: p.shiftSide !== 'none' ? 'any' : 'none',
      superSide: p.superSide !== 'none' ? 'any' : 'none',
    })
  }
  return canonicalizeParsedShortcut(p)
}

export function shortcutsOverlap(
  rawA: string | undefined | null,
  rawB: string | undefined | null,
): boolean {
  const a = parseShortcut(rawA)
  const b = parseShortcut(rawB)
  if (!a || !b || a.kind !== b.kind) return false
  if (a.kind === 'single_fn') return true
  if (a.kind === 'double_tap') {
    if (a.tapTarget !== b.tapTarget) return false
    if (a.tapTarget === 'fn') return true
    return sidesOverlap(a.tapSide ?? 'any', b.tapSide ?? 'any')
  }
  if (a.key.toLowerCase() !== b.key.toLowerCase()) return false
  return (
    sidesOverlap(a.ctrlSide, b.ctrlSide) &&
    sidesOverlap(a.altSide, b.altSide) &&
    sidesOverlap(a.shiftSide, b.shiftSide) &&
    sidesOverlap(a.superSide, b.superSide)
  )
}

function sideMatchesEvent(
  side: ModifierSide,
  flagActive: boolean,
  leftHeld: boolean,
  rightHeld: boolean,
): boolean {
  if (side === 'none') return !flagActive
  if (!flagActive) return false
  if (side === 'any') return true
  if (side === 'left') return leftHeld && !rightHeld
  if (side === 'right') return rightHeld && !leftHeld
  if (side === 'both') return leftHeld && rightHeld
  return false
}

export function matchesShortcut(
  e: KeyboardEvent,
  shortcut: string | undefined | null,
  heldSidesOverride?: HeldModifierState,
): boolean {
  ensureGlobalSideTracker()
  const parsed = parseShortcut(shortcut)
  if (!parsed || parsed.kind !== 'combo') return false
  const sides = heldSidesOverride ?? globalHeldSides
  if (
    !sideMatchesEvent(
      parsed.ctrlSide,
      Boolean(e.ctrlKey),
      Boolean(sides.leftCtrl),
      Boolean(sides.rightCtrl),
    ) ||
    !sideMatchesEvent(
      parsed.altSide,
      Boolean(e.altKey),
      Boolean(sides.leftAlt),
      Boolean(sides.rightAlt),
    ) ||
    !sideMatchesEvent(
      parsed.shiftSide,
      Boolean(e.shiftKey),
      Boolean(sides.leftShift),
      Boolean(sides.rightShift),
    ) ||
    !sideMatchesEvent(
      parsed.superSide,
      Boolean(e.metaKey),
      Boolean(sides.leftSuper),
      Boolean(sides.rightSuper),
    )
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

function formatMacSideSymbol(sym: string, side: ModifierSide): string {
  if (side === 'any') return sym
  if (side === 'left') return `左${sym}`
  if (side === 'right') return `右${sym}`
  if (side === 'both') return `左${sym}右${sym}`
  return ''
}

function appendDesktopSideTokens(tokens: string[], label: string, side: ModifierSide): void {
  if (side === 'any') tokens.push(label)
  else if (side === 'left') tokens.push(`左${label}`)
  else if (side === 'right') tokens.push(`右${label}`)
  else if (side === 'both') tokens.push(`左${label}`, `右${label}`)
}

function formatDesktopSingleSide(label: string, side?: ModifierSide): string {
  if (side === 'left') return `左${label}`
  if (side === 'right') return `右${label}`
  return label
}

export function formatShortcutDisplay(
  shortcut: string | undefined | null,
  platformOrIsWin?: HostPlatform | boolean,
): string {
  const parsed = parseShortcut(shortcut)
  if (!parsed) return ''
  const plat = resolvePlatformArg(platformOrIsWin)

  if (parsed.kind === 'single_fn') {
    return 'Fn'
  }
  if (parsed.kind === 'double_tap') {
    if (parsed.tapTarget === 'fn') return '双击 Fn'
    if (plat === 'darwin') {
      const side = parsed.tapSide ?? 'any'
      if (parsed.tapTarget === 'ctrl') return `双击 ${formatMacSideSymbol('⌃', side)}`
      if (parsed.tapTarget === 'alt') return `双击 ${formatMacSideSymbol('⌥', side)}`
      if (parsed.tapTarget === 'shift') return `双击 ${formatMacSideSymbol('⇧', side)}`
      if (parsed.tapTarget === 'super') return `双击 ${formatMacSideSymbol('⌘', side)}`
      return ''
    }
    const superLabel = plat === 'linux' ? 'Super' : 'Win'
    if (parsed.tapTarget === 'ctrl') {
      return `双击 ${formatDesktopSingleSide('Ctrl', parsed.tapSide)}`
    }
    if (parsed.tapTarget === 'alt') {
      return `双击 ${formatDesktopSingleSide('Alt', parsed.tapSide)}`
    }
    if (parsed.tapTarget === 'shift') {
      return `双击 ${formatDesktopSingleSide('Shift', parsed.tapSide)}`
    }
    if (parsed.tapTarget === 'super') {
      return `双击 ${formatDesktopSingleSide(superLabel, parsed.tapSide)}`
    }
    return ''
  }

  if (plat !== 'darwin') {
    const superLabel = plat === 'linux' ? 'Super' : 'Win'
    const tokens: string[] = []
    appendDesktopSideTokens(tokens, 'Ctrl', parsed.ctrlSide)
    appendDesktopSideTokens(tokens, 'Alt', parsed.altSide)
    appendDesktopSideTokens(tokens, 'Shift', parsed.shiftSide)
    appendDesktopSideTokens(tokens, superLabel, parsed.superSide)
    tokens.push(KEY_DISPLAY_MAP_WIN[parsed.key] ?? parsed.key)
    return tokens.join('+')
  }

  let out = ''
  out += formatMacSideSymbol('⌃', parsed.ctrlSide)
  out += formatMacSideSymbol('⌥', parsed.altSide)
  out += formatMacSideSymbol('⇧', parsed.shiftSide)
  out += formatMacSideSymbol('⌘', parsed.superSide)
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
  const parsed = parseShortcut(candidate)
  if (!parsed) return null
  const canonical = canonicalizeParsedShortcut(parsed)
  if (!canonical) return null

  const plat = resolvePlatformArg(platformOrIsWin)
  const isPopup = POPUP_SCOPED_SHORTCUT_FIELDS.has(field)

  if (isPopup && parsed.kind !== 'combo') {
    return '弹窗内快捷键需使用组合键或功能键，不支持双击修饰键或 Fn 单独触发'
  }
  if ((parsed.kind === 'single_fn' || parsed.tapTarget === 'fn') && plat !== 'darwin') {
    return 'Fn 键快捷触发仅支持 macOS'
  }
  if (
    plat === 'linux' &&
    !isPopup &&
    (parsed.kind !== 'combo' || hasSidedModifiers(canonical))
  ) {
    return 'Linux 平台请使用标准组合键或通过 XDG GlobalShortcuts Portal 配置全局热键'
  }

  const sysMap =
    plat === 'windows'
      ? RESERVED_SYSTEM_SHORTCUTS_WIN
      : plat === 'linux'
        ? RESERVED_SYSTEM_SHORTCUTS_LINUX
        : RESERVED_SYSTEM_SHORTCUTS_MAC
  const popupMap = plat !== 'darwin' ? RESERVED_POPUP_SHORTCUTS_WIN : RESERVED_POPUP_SHORTCUTS_MAC

  for (const [sysKey, sysLabel] of Object.entries(sysMap)) {
    if (shortcutsOverlap(canonical, sysKey)) {
      return `快捷键 ${formatShortcutDisplay(canonical, plat)} 已被系统功能「${sysLabel}」保留`
    }
  }

  if (isPopup) {
    for (const [popKey, popLabel] of Object.entries(popupMap)) {
      if (shortcutsOverlap(canonical, popKey)) {
        return `快捷键 ${formatShortcutDisplay(canonical, plat)} 已被弹窗内置功能「${popLabel}」占用`
      }
    }
  }

  for (const other of ALL_SHORTCUT_FIELDS) {
    if (other === field) continue
    if (shortcutsOverlap(currentCfg[other], canonical)) {
      return `快捷键冲突：「${SHORTCUT_FIELD_LABELS[other]}」已使用 ${formatShortcutDisplay(currentCfg[other], plat)}`
    }
  }

  return null
}

export interface SpecialShortcutPresetItem {
  value: string
  label: string
}

export interface SpecialShortcutPresetGroup {
  id: string
  title: string
  items: SpecialShortcutPresetItem[]
}

export function getSpecialShortcutPresetGroups(
  platformOrIsWin?: HostPlatform | boolean,
): SpecialShortcutPresetGroup[] {
  const plat = resolvePlatformArg(platformOrIsWin)
  if (plat === 'linux') {
    return []
  }
  if (plat === 'darwin') {
    return [
      {
        id: 'fn',
        title: 'Fn 键',
        items: [
          { value: 'Fn', label: '单击 Fn' },
          { value: 'DoubleTap+Fn', label: '双击 Fn' },
        ],
      },
      {
        id: 'opt',
        title: '双击 Option (⌥)',
        items: [
          { value: 'DoubleTap+LeftAlt', label: '双击 左⌥' },
          { value: 'DoubleTap+RightAlt', label: '双击 右⌥' },
          { value: 'DoubleTap+Alt', label: '双击 ⌥（不限左右）' },
        ],
      },
      {
        id: 'cmd',
        title: '双击 Command (⌘)',
        items: [
          { value: 'DoubleTap+LeftSuper', label: '双击 左⌘' },
          { value: 'DoubleTap+RightSuper', label: '双击 右⌘' },
          { value: 'DoubleTap+Super', label: '双击 ⌘（不限左右）' },
        ],
      },
      {
        id: 'ctrl',
        title: '双击 Control (⌃)',
        items: [
          { value: 'DoubleTap+LeftCtrl', label: '双击 左⌃' },
          { value: 'DoubleTap+RightCtrl', label: '双击 右⌃' },
          { value: 'DoubleTap+Ctrl', label: '双击 ⌃（不限左右）' },
        ],
      },
      {
        id: 'shift',
        title: '双击 Shift (⇧)',
        items: [
          { value: 'DoubleTap+LeftShift', label: '双击 左⇧' },
          { value: 'DoubleTap+RightShift', label: '双击 右⇧' },
          { value: 'DoubleTap+Shift', label: '双击 ⇧（不限左右）' },
        ],
      },
    ]
  }

  return [
    {
      id: 'alt',
      title: '双击 Alt',
      items: [
        { value: 'DoubleTap+LeftAlt', label: '双击 左Alt' },
        { value: 'DoubleTap+RightAlt', label: '双击 右Alt' },
        { value: 'DoubleTap+Alt', label: '双击 Alt（不限左右）' },
      ],
    },
    {
      id: 'ctrl',
      title: '双击 Ctrl',
      items: [
        { value: 'DoubleTap+LeftCtrl', label: '双击 左Ctrl' },
        { value: 'DoubleTap+RightCtrl', label: '双击 右Ctrl' },
        { value: 'DoubleTap+Ctrl', label: '双击 Ctrl（不限左右）' },
      ],
    },
    {
      id: 'shift',
      title: '双击 Shift',
      items: [
        { value: 'DoubleTap+LeftShift', label: '双击 左Shift' },
        { value: 'DoubleTap+RightShift', label: '双击 右Shift' },
        { value: 'DoubleTap+Shift', label: '双击 Shift（不限左右）' },
      ],
    },
    {
      id: 'win',
      title: '双击 Win',
      items: [
        { value: 'DoubleTap+LeftSuper', label: '双击 左Win' },
        { value: 'DoubleTap+RightSuper', label: '双击 右Win' },
        { value: 'DoubleTap+Super', label: '双击 Win（不限左右）' },
      ],
    },
  ]
}

export interface ShortcutRecorderCallbacks {
  onRecorded: (shortcut: string) => void
  onCancel: () => void
  onPendingHintChange?: (hint: string) => void
  maxHoldMs?: number
  maxGapMs?: number
}

export interface ShortcutRecorderController {
  handleKeyDown: (e: KeyboardEvent, nowMs?: number) => void
  handleKeyUp: (e: KeyboardEvent, nowMs?: number) => void
  handleNativeFnTransition: (down: boolean, nowMs?: number) => void
  reset: () => void
}

export function createShortcutRecorder(
  callbacks: ShortcutRecorderCallbacks,
  platformOrIsWin?: HostPlatform | boolean,
): ShortcutRecorderController {
  const plat = resolvePlatformArg(platformOrIsWin)
  const maxHoldMs = callbacks.maxHoldMs ?? 350
  const maxGapMs = callbacks.maxGapMs ?? 320

  const heldTokens = new Set<string>()
  const heldSides: Required<HeldModifierState> = {
    leftCtrl: false,
    rightCtrl: false,
    leftAlt: false,
    rightAlt: false,
    leftShift: false,
    rightShift: false,
    leftSuper: false,
    rightSuper: false,
  }

  let activeTapToken: string | null = null
  let activeTapDownAt = 0
  let contaminated = false
  let lastTapToken: string | null = null
  let lastTapUpAt = 0
  let pendingFnTimer: ReturnType<typeof setTimeout> | null = null
  let lastDomFnAt = -1000

  function clearPendingFnTimer(): void {
    if (pendingFnTimer !== null) {
      clearTimeout(pendingFnTimer)
      pendingFnTimer = null
    }
  }

  function setHint(hint: string): void {
    callbacks.onPendingHintChange?.(hint)
  }

  function reset(): void {
    clearPendingFnTimer()
    heldTokens.clear()
    heldSides.leftCtrl = false
    heldSides.rightCtrl = false
    heldSides.leftAlt = false
    heldSides.rightAlt = false
    heldSides.leftShift = false
    heldSides.rightShift = false
    heldSides.leftSuper = false
    heldSides.rightSuper = false
    activeTapToken = null
    activeTapDownAt = 0
    contaminated = false
    lastTapToken = null
    lastTapUpAt = 0
    setHint('')
  }

  function formatSingleModLabel(tok: string): string {
    const dt = formatShortcutDisplay(`DoubleTap+${tok}`, plat)
    return dt.replace(/^双击\s*/, '') || tok
  }

  function onModifierDown(tok: string, now: number): void {
    if (heldTokens.has(tok)) {
      return
    }
    heldTokens.add(tok)
    updateHeldSideToken(heldSides, tok, true)
    clearPendingFnTimer()

    if (heldTokens.size > 1) {
      contaminated = true
      activeTapToken = null
      lastTapToken = null
      lastTapUpAt = 0
      setHint('')
      return
    }

    if (lastTapToken && now - lastTapUpAt > maxGapMs) {
      lastTapToken = null
      lastTapUpAt = 0
      setHint('')
    }
    activeTapToken = tok
    activeTapDownAt = now
    contaminated = false
  }

  function onModifierUp(tok: string, now: number, e?: KeyboardEvent): void {
    const wasHeld = heldTokens.delete(tok)
    updateHeldSideToken(heldSides, tok, false)
    if (e) {
      if (!e.ctrlKey) {
        heldTokens.delete('LeftCtrl')
        heldTokens.delete('RightCtrl')
        heldTokens.delete('Ctrl')
      }
      if (!e.altKey) {
        heldTokens.delete('LeftAlt')
        heldTokens.delete('RightAlt')
        heldTokens.delete('Alt')
      }
      if (!e.shiftKey) {
        heldTokens.delete('LeftShift')
        heldTokens.delete('RightShift')
        heldTokens.delete('Shift')
      }
      if (!e.metaKey) {
        heldTokens.delete('LeftSuper')
        heldTokens.delete('RightSuper')
        heldTokens.delete('Super')
      }
      pruneHeldStateFromEventFlags(heldSides, e)
    }
    if (!wasHeld) {
      return
    }

    const downAt = activeTapDownAt
    const isClean =
      !contaminated &&
      activeTapToken === tok &&
      heldTokens.size === 0 &&
      downAt > 0 &&
      now - downAt <= maxHoldMs

    activeTapToken = null
    activeTapDownAt = 0

    if (!isClean) {
      lastTapToken = null
      lastTapUpAt = 0
      setHint('')
      return
    }

    const gap = downAt - lastTapUpAt
    if (lastTapToken === tok && lastTapUpAt > 0 && gap >= 0 && gap <= maxGapMs) {
      reset()
      callbacks.onRecorded(`DoubleTap+${tok}`)
      return
    }

    lastTapToken = tok
    lastTapUpAt = now

    if (tok === 'Fn') {
      setHint('再按一次录为双击 Fn...')
      clearPendingFnTimer()
      pendingFnTimer = setTimeout(() => {
        pendingFnTimer = null
        reset()
        callbacks.onRecorded('Fn')
      }, maxGapMs)
    } else {
      setHint(`再按一次 ${formatSingleModLabel(tok)}...`)
    }
  }

  return {
    handleKeyDown(e: KeyboardEvent, nowMs?: number) {
      if (e.isComposing || e.keyCode === 229) return
      const now = nowMs ?? Date.now()
      e.preventDefault()

      if (e.key === 'Escape') {
        reset()
        callbacks.onCancel()
        return
      }

      const modTok = extractPhysicalModifierToken(e)
      if (modTok) {
        if (modTok === 'Fn') {
          lastDomFnAt = now
        }
        onModifierDown(modTok, now)
        return
      }

      clearPendingFnTimer()
      contaminated = true
      lastTapToken = null
      lastTapUpAt = 0
      setHint('')

      const combo = recordShortcutFromEvent(e, heldSides)
      if (!combo) {
        return
      }
      reset()
      callbacks.onRecorded(combo)
    },

    handleKeyUp(e: KeyboardEvent, nowMs?: number) {
      const modTok = extractPhysicalModifierToken(e)
      if (!modTok) return
      const now = nowMs ?? Date.now()
      if (modTok === 'Fn') {
        lastDomFnAt = now
      }
      onModifierUp(modTok, now, e)
    },

    handleNativeFnTransition(down: boolean, nowMs?: number) {
      const now = nowMs ?? Date.now()
      // Skip if WebView already delivered a DOM Fn event within 40ms
      if (Math.abs(now - lastDomFnAt) < 40) {
        return
      }
      if (down) {
        onModifierDown('Fn', now)
      } else {
        onModifierUp('Fn', now)
      }
    },

    reset,
  }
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
  // 若用户将唤起热键本身设为了单修饰键 Ctrl+<Key>（含左/右 Ctrl），则让位给未松手连按发送，避免切组冲突
  const parsed = parseShortcut(quickPhraseShortcut)
  if (
    parsed &&
    parsed.kind === 'combo' &&
    parsed.ctrl &&
    !parsed.alt &&
    !parsed.shift &&
    !parsed.superKey
  ) {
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
  // 兼容用户按下唤起组合热键（如 ⇧⌘K、右⌥K 或 Alt+Shift+K）后手指尚未完全松开修饰键就立即按 1~0 的连贯操作
  const parsed = parseShortcut(quickPhraseShortcut)
  if (
    parsed &&
    parsed.kind === 'combo' &&
    (parsed.ctrl || parsed.alt || parsed.shift || parsed.superKey)
  ) {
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
