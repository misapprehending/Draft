const statusLine = document.querySelector('#status')
async function refresh() {
  try {
    const response = await fetch('/release')
    if (!response.ok) throw Error()
    const data = await response.json()
    statusLine.textContent = data.version ? 'Latest release · ' + data.version : 'Awaiting first release'
    for (const id of ['chrome','firefox','windows']) {
      const link = document.getElementById(id)
      const label = link.querySelector('span') || link
      const asset = data[id]
      const browser = id === 'chrome' ? 'Chrome' : 'Firefox'
      link.href = asset?.url || 'https://github.com/misapprehending/Draft/releases/latest'
      link.title = asset?.name || 'View releases on GitHub'
      label.textContent = id === 'windows'
        ? (asset ? 'download the Windows x64 ZIP' : 'find the Windows x64 ZIP on GitHub ↗')
        : (asset ? 'Download for ' + browser : browser + ' releases ↗')
    }
  } catch {
    statusLine.textContent = 'Couldn’t check latest release'
  }
}
refresh()
setInterval(() => { if (!document.hidden) refresh() }, 300000)

document.querySelector('#copy').addEventListener('click', async event => {
  const button = event.currentTarget
  const command = document.querySelector('#command')
  try {
    await navigator.clipboard.writeText(command.textContent)
    button.textContent = 'Copied'
  } catch {
    const range = document.createRange()
    range.selectNodeContents(command)
    window.getSelection().removeAllRanges()
    window.getSelection().addRange(range)
    button.textContent = 'Selected'
  }
  setTimeout(() => { button.textContent = 'Copy' }, 2000)
})
