import { computed, toValue, type MaybeRefOrGetter } from 'vue'

export const DEFAULT_PANEL_OPACITY = 100
export const MIN_PANEL_OPACITY = 40
export const MAX_PANEL_OPACITY = 100

export const DEFAULT_PANEL_FONT_SCALE = 100
export const MIN_PANEL_FONT_SCALE = 80
export const MAX_PANEL_FONT_SCALE = 150

export function clampPanelOpacity(val: unknown): number {
  const n = Math.trunc(Number(val))
  if (!Number.isFinite(n) || n <= 0) return DEFAULT_PANEL_OPACITY
  if (n < MIN_PANEL_OPACITY) return MIN_PANEL_OPACITY
  if (n > MAX_PANEL_OPACITY) return MAX_PANEL_OPACITY
  return n
}

export function clampPanelFontScale(val: unknown): number {
  const n = Math.trunc(Number(val))
  if (!Number.isFinite(n) || n <= 0) return DEFAULT_PANEL_FONT_SCALE
  if (n < MIN_PANEL_FONT_SCALE) return MIN_PANEL_FONT_SCALE
  if (n > MAX_PANEL_FONT_SCALE) return MAX_PANEL_FONT_SCALE
  return n
}

export function computePanelAppearanceVars(
  opacityPct: unknown,
  fontScalePct: unknown,
): Record<string, string> {
  const op = clampPanelOpacity(opacityPct)
  const fs = clampPanelFontScale(fontScalePct)
  const alpha = op / 100
  const scale = fs / 100

  const cardAlphaLight = alpha >= 1 ? 1 : 0.14 + 0.86 * Math.pow(alpha, 4)
  const cardAlphaDark = alpha >= 1 ? 1 : 0.18 + 0.82 * Math.pow(alpha, 4)

  return {
    '--cg-bg-alpha': Number(alpha.toFixed(3)).toString(),
    '--cg-card-alpha-light': Number(cardAlphaLight.toFixed(3)).toString(),
    '--cg-card-alpha-dark': Number(cardAlphaDark.toFixed(3)).toString(),
    '--cg-font-scale': Number(scale.toFixed(3)).toString(),
  }
}

export function usePanelAppearance(
  opacityPct: MaybeRefOrGetter<number | undefined>,
  fontScalePct: MaybeRefOrGetter<number | undefined>,
) {
  return computed(() => computePanelAppearanceVars(toValue(opacityPct), toValue(fontScalePct)))
}
