import { expect, test } from 'claude-code/testing'

import { imagePaths } from '../hooks/paths'

const paths = (text: string) => imagePaths(text, '/work', '/home/me')

const reply = (text: string) =>
  ({
    plugin: 'inline-images',
    component: 'AssistantMessage',
    surface: 'terminal',
    requestId: 'reply',
    viewport: { columns: 100, rows: 40 },
    props: { text, isFirstOfReply: true },
  }) as const

test('finds the ways a reply writes a path', async () => {
  expect(paths('Saved /tmp/a.png.')).toEqual(['/tmp/a.png'])
  expect(paths('see `/tmp/Screen Shot 1.png` and "out/b.JPG"')).toEqual(['/tmp/Screen Shot 1.png', '/work/out/b.JPG'])
  expect(paths('[chart](./c%20d.webp) **~/e.heic**')).toEqual(['/work/c d.webp', '/home/me/e.heic'])
  expect(paths('file:///tmp/f%20g.gif')).toEqual(['/tmp/f g.gif'])
  expect(paths('- /tmp/a.png\n- /tmp/a.png\n- /tmp/b.png')).toEqual(['/tmp/a.png', '/tmp/b.png'])
})

test('leaves web addresses and other files alone', async () => {
  expect(paths('https://x.dev/a.png [b](https://x.dev/b.png) `https://x.dev/c.png`')).toEqual([])
  expect(paths('main.go a.png.bak /tmp/png notes.md')).toEqual([])
})

test('draws a picture that opens in Preview', async ($, on) => {
  const ran: string[][] = []
  on('env.get', (_, e) => ({ value: e.name === 'HOME' ? '/home/me' : '/tmp' }))
  on('session.cwd', () => ({ value: '/work' }))
  on('fs.stat', () => ({ value: { kind: 'file', size: 900, mtimeMs: 1, isLink: false, version: 1 } }))
  on('fs.read', () => ({ value: { base64: 'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAIAAACQd1PeAAAADElEQVR4nGP4z8AAAAMBAQDJ/pLvAAAAAElFTkSuQmCC' } }))
  on('fs.remove', () => ({ value: undefined }))
  on('process.run', (_, e) => {
    ran.push([...e.argv])
    const stdout = e.argv.includes('-g') ? '  pixelWidth: 1600\n  pixelHeight: 1700\n' : ''
    return { value: { exitCode: 0, stdout, stderr: '', isStdoutTruncated: false, isStderrTruncated: false } }
  })

  const ui = await $.ui.mount(reply('Saved /tmp/a.png'))
  const image = await ui.find({ type: 'Image' })
  expect(image?.props).toMatchObject({ alt: 'a.png', columns: 40, rows: 20 })
  await ui.press({ key: '/tmp/a.png' })
  expect(ran.at(-1)).toEqual(['/usr/bin/open', '-a', 'Preview', '/tmp/a.png'])
  await ui.unmount()
})

test('turns a portrait phone photo upright', async ($, on) => {
  const ran: string[][] = []
  on('env.get', (_, e) => ({ value: e.name === 'HOME' ? '/home/me' : '/tmp' }))
  on('session.cwd', () => ({ value: '/work' }))
  on('fs.stat', () => ({ value: { kind: 'file', size: 900, mtimeMs: 1, isLink: false, version: 1 } }))
  on('fs.read', () => ({ value: { base64: 'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAIAAACQd1PeAAAADElEQVR4nGP4z8AAAAMBAQDJ/pLvAAAAAElFTkSuQmCC' } }))
  on('fs.remove', () => ({ value: undefined }))
  on('process.run', (_, e) => {
    ran.push([...e.argv])
    const stdout = e.argv[0] === '/usr/bin/osascript' ? '6\n' : e.argv.includes('-g') ? '  pixelWidth: 1700\n  pixelHeight: 1600\n' : ''
    return { value: { exitCode: 0, stdout, stderr: '', isStdoutTruncated: false, isStderrTruncated: false } }
  })

  const ui = await $.ui.mount(reply('Saved /tmp/a.jpg'))
  const image = await ui.find({ type: 'Image' })
  expect(image?.props).toMatchObject({ alt: 'a.jpg', columns: 40, rows: 20 })
  expect(ran.some(argv => argv.join(' ').includes('-r 90'))).toBe(true)
  await ui.unmount()
})

test('a missing file draws nothing extra', async ($, on) => {
  on('env.get', () => ({ value: '/home/me' }))
  on('session.cwd', () => ({ value: '/work' }))
  on('fs.stat', () => {
    throw new Error('fs.stat failed: ENOENT')
  })

  const ui = await $.ui.mount(reply('Saved /tmp/gone.png'))
  expect(await ui.find({ type: 'Image' })).toBeUndefined()
  await ui.unmount()
})
