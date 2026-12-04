// Weather for the dynamic capsule.
//
// The page asks the host (/api/weather) rather than a public API: the host owns
// the saved location and can reach the forecast services from Go, where the
// browser's CORS rules don't apply. The location itself lives in the
// personal-data folder (Data/User/weather.json), not in WebView2's cache, so a
// cache wipe or a portable copy keeps it.
//
// On every launch the page asks the browser for a fresh fix (maximumAge: 0, so
// the OS cache is never used) and reports it back; that fix is what makes the
// forecast follow the machine instead of the last city. Without permission the
// host falls back to its IP-based location, so the capsule still has weather.
import { writable } from 'svelte/store'

export interface WeatherNow {
  ok: boolean
  city?: string
  text?: string
  temp: number
  temp_max: number
  temp_min: number
  wind_kmh: number
  humidity: number
  code: number
  updated_at?: string
  source?: string
  need_location?: boolean
  error?: string
}

export const weatherNow = writable<WeatherNow | null>(null)
/** True once the browser refused a location fix, so the UI can say why. */
export const weatherGeolocationDenied = writable(false)
/** True while a location fix is being requested. */
export const weatherLocating = writable(false)

async function requestJSON<T>(url: string, init?: RequestInit, timeoutMs = 12_000): Promise<T | null> {
  const ctrl = new AbortController()
  const timer = setTimeout(() => ctrl.abort(), timeoutMs)
  try {
    const res = await fetch(url, { ...init, signal: ctrl.signal })
    if (!res.ok) return null
    return (await res.json()) as T
  } catch {
    return null
  } finally {
    clearTimeout(timer)
  }
}

/** Load today's weather from the host. Cheap to call; the host caches 10 min. */
export async function refreshWeather(): Promise<void> {
  const body = await requestJSON<WeatherNow>('/api/weather')
  if (body) weatherNow.set(body)
}

/**
 * Ask the browser for a fresh position and hand it to the host. `maximumAge: 0`
 * is deliberate: the requirement is a fresh fix, never a cached one. A denial is
 * not an error — the host already has (or will fetch) an IP-based location.
 */
export async function requestWeatherLocation(): Promise<void> {
  if (typeof navigator === 'undefined' || !navigator.geolocation) {
    weatherGeolocationDenied.set(true)
    return
  }
  // Respect a recorded denial without prompting again; a fresh profile has no
  // state yet and gets the one prompt.
  try {
    const permission = await navigator.permissions?.query({ name: 'geolocation' as PermissionName })
    if (permission?.state === 'denied') {
      weatherGeolocationDenied.set(true)
      return
    }
  } catch { /* Permissions API absent: just ask */ }

  weatherLocating.set(true)
  await new Promise<void>((resolve) => {
    navigator.geolocation.getCurrentPosition(
      async (pos) => {
        const ok = await requestJSON<{ ok: boolean; city?: string }>('/api/weather/location', {
          method: 'POST',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({ lat: pos.coords.latitude, lon: pos.coords.longitude }),
        }, 10_000)
        if (ok?.city) {
          weatherNow.update((w) => (w ? { ...w, city: ok.city } : w))
        }
        weatherLocating.set(false)
        await refreshWeather()
        resolve()
      },
      () => {
        weatherGeolocationDenied.set(true)
        weatherLocating.set(false)
        // Still worth a read: the host's IP-based fallback may be seeded.
        void refreshWeather().then(() => resolve())
      },
      { enableHighAccuracy: false, timeout: 8_000, maximumAge: 0 },
    )
  })
}

/**
 * Boot entry: read what the host has, ask for a fresh fix, and re-read. The
 * interval keeps a long-running window from showing yesterday's temperature.
 */
export function initWeather(): () => void {
  if (typeof window === 'undefined') return () => {}
  void refreshWeather()
  void requestWeatherLocation()
  const timer = setInterval(() => {
    if (!document.hidden) void refreshWeather()
  }, 30 * 60 * 1000)
  const onVisible = () => {
    if (!document.hidden) void refreshWeather()
  }
  document.addEventListener('visibilitychange', onVisible)
  return () => {
    clearInterval(timer)
    document.removeEventListener('visibilitychange', onVisible)
  }
}

/** Iconify name for the capsule's weather glyph. */
export function weatherIcon(code: number): string {
  if (code === 0 || code === 1) return 'lucide:sun'
  if (code === 2) return 'lucide:cloud-sun'
  if (code === 3) return 'lucide:cloud'
  if (code === 45 || code === 48) return 'lucide:cloud-fog'
  if (code >= 51 && code <= 57) return 'lucide:cloud-drizzle'
  if (code >= 61 && code <= 67) return 'lucide:cloud-rain'
  if (code >= 71 && code <= 77) return 'lucide:snowflake'
  if (code >= 80 && code <= 82) return 'lucide:cloud-rain-wind'
  if (code >= 85 && code <= 86) return 'lucide:cloud-snow'
  if (code >= 95) return 'lucide:cloud-lightning'
  return 'lucide:cloud'
}
