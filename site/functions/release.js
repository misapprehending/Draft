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

// GitHub's unauthenticated API quota is shared by Cloudflare edge requests.
async function fromRedirect() {
  const base = 'https://github.com/' + repo + '/releases'
  const result = await fetch(base + '/latest', {
    method: 'HEAD', redirect: 'manual', signal: AbortSignal.timeout(6000)
  })
  const location = result.headers.get('location')
  if (location === base) return {}
  const tag = location?.split('/').pop()
  if (!/^v\d+\.\d+\.\d+$/.test(tag) || location !== base + '/tag/' + tag) {
    throw new Error('Unexpected release redirect')
  }
  const names = ['Draft-Chrome.zip', 'Draft-Firefox-' + tag.slice(1) + '.xpi', 'Draft-Windows-x64.zip']
  const assets = await Promise.all(names.map(async name => {
    const url = base + '/download/' + tag + '/' + name
    const response = await fetch(url, {
      method: 'HEAD', redirect: 'manual', signal: AbortSignal.timeout(6000)
    })
    return {name, browser_download_url:url, state:response.status === 302 ? 'uploaded' : 'missing'}
  }))
  return describe({tag_name:tag, assets})
}

export async function onRequestGet({request, waitUntil}) {
  const cache = caches.default
  const key = new Request(new URL('/release?v=2', request.url))
  const hit = await cache.match(key)
  if (hit) return hit
  const response = await fetch('https://api.github.com/repos/' + repo + '/releases/latest', {
    headers: {'User-Agent':'Draft-Pages', Accept:'application/vnd.github+json'},
    signal: AbortSignal.timeout(8000)
  }).catch(() => null)
  const data = response?.ok ? describe(await response.json()) : await fromRedirect().catch(() => null)
  if (!data) return new Response(null, {status:503})
  const result = Response.json(data, {
    headers: {'Cache-Control':'public, max-age=60, s-maxage=300'}
  })
  if (data.version && data.chrome && data.firefox && data.windows) waitUntil(cache.put(key, result.clone()))
  return result
}
