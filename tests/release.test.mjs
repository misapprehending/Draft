import test from 'node:test'
import assert from 'node:assert/strict'
import {describe} from '../site/functions/release.js'

const asset = name => ({
  name, state: 'uploaded',
  browser_download_url: 'https://github.com/misapprehending/Draft/releases/download/v2.0.0/' + name
})

test('select the installable Chrome and signed Firefox packages', () => {
  const result = describe({tag_name:'v2.0.0', assets:[
    'draft-chrome-store.zip','Draft-Firefox-2.0.0.zip','Draft-Chrome.zip',
    'Draft-Windows-x64.zip','Draft-Firefox-2.0.0.xpi'
  ].map(asset)})
  assert.equal(result.version, 'v2.0.0')
  assert.equal(result.chrome.name,'Draft-Chrome.zip')
  assert.equal(result.firefox.name,'Draft-Firefox-2.0.0.xpi')
  assert.equal(result.windows.name,'Draft-Windows-x64.zip')
})

test('ignore incomplete, external and store-only assets', () => {
  const result = describe({tag_name:'v2', assets:[
    {...asset('a.xpi'),state:'new'},
    {...asset('Draft-Chrome.zip'),browser_download_url:'https://example.org'},
    asset('draft-chrome-store.zip')
  ]})
  assert.deepEqual(result,{version:'v2',chrome:null,firefox:null,windows:null})
})
