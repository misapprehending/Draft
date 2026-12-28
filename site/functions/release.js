const repo = 'misapprehending/Draft'

export function describe(release) {
  const assets = release.assets.filter(a => a.state === 'uploaded' &&
    a.browser_download_url.startsWith('https://github.com/' + repo + '/releases/download/'))
  function pick(pattern) {
    const asset = assets.find(a => pattern.test(a.name))
    return asset ? {url: asset.browser_download_url, name: asset.name} : null
  }
  return {
    version: release.tag_name,
    chrome: pick(/^(?!.*store).*chrome.*\.zip$/i),
    firefox: pick(/\.xpi$/i),
    windows: pick(/windows.*x64.*\.zip$/i)
  }
}

export async function onRequestGet({request, waitUntil}) {
  const cache = caches.default
  const key = new Request(new URL('/release', request.url))
  const hit = await cache.match(key)
  if (hit) return hit
  const response = await fetch('https://api.github.com/repos/' + repo + '/releases/latest', {
    headers: {'User-Agent':'Draft-Pages', Accept:'application/vnd.github+json'},
    signal: AbortSignal.timeout(8000)
  })
  if (!response.ok && response.status !== 404) return new Response(null, {status:503})
  const result = Response.json(response.ok ? describe(await response.json()) : {}, {
    headers: {'Cache-Control':'public, max-age=60, s-maxage=300'}
  })
  waitUntil(cache.put(key, result.clone()))
  return result
}
