import { toValue, watchEffect, type MaybeRefOrGetter } from 'vue'

export function useTheme(themePref: MaybeRefOrGetter<'system' | 'light' | 'dark'>) {
  watchEffect((onCleanup) => {
    const mode = toValue(themePref)
    const mql =
      typeof window !== 'undefined' && typeof window.matchMedia === 'function'
        ? window.matchMedia('(prefers-color-scheme: dark)')
        : null

    const apply = () => {
      const isDark = mode === 'dark' || (mode === 'system' && Boolean(mql?.matches))
      document.documentElement.classList.toggle('dark', isDark)
      document.documentElement.style.colorScheme = isDark ? 'dark' : 'light'
    }
    apply()

    if (mode === 'system' && mql?.addEventListener) {
      mql.addEventListener('change', apply)
      onCleanup(() => mql.removeEventListener('change', apply))
    }
  })
}
