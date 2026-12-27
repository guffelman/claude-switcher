import { expect, test } from 'claude-code/testing'
import type { TestBody } from 'claude-code/testing'

import { imagePaths } from '../hooks/paths'

const places = (text: string) => imagePaths(text, '/work', '/home/me')
const paths = (text: string) => places(text).map(([first]) => first)

const SEEN = { first: 0, last: 20, of: 21 }

const reply = (text: string, onScreen: typeof SEEN | null | undefined = SEEN) =>
  ({
    plugin: 'inline-images',
    component: 'AssistantMessage',
    surface: 'terminal',
    requestId: 'reply',
    viewport: { columns: 100, rows: 40 },
    props: { text, isFirstOfReply: true, onScreen },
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

test('looks for a bare name in the folder the reply names', async () => {
  expect(places('Both are in `/repo/reports/`: `map-1.png` and `map-2.png`.')).toEqual([
    ['/repo/reports/map-1.png', '/work/map-1.png'],
    ['/repo/reports/map-2.png', '/work/map-2.png'],
  ])
  expect(places("It's saved in `/home/me/Pictures/banners` as `v.gif` (5.7 MB)")).toEqual([['/home/me/Pictures/banners/v.gif', '/work/v.gif']])
  expect(places('Saved a.png in ~/Pictures.')).toEqual([['/work/a.png', '/home/me/Pictures/a.png']])
  expect(places('`/one/`: `a.png`, then `out/two/`: `b.png`')).toEqual([
    ['/one/a.png', '/work/a.png', '/work/out/two/a.png'],
    ['/work/out/two/b.png', '/one/b.png', '/work/b.png'],
  ])
  expect(places('`/tmp/x/a.png` and `b.png`')).toEqual([['/tmp/x/a.png'], ['/tmp/x/b.png', '/work/b.png']])
  expect(places('See https://x.dev/files/ and `https://x.dev/more/` for `a.png`')).toEqual([['/work/a.png']])
  expect(places('In `/repo/`: `out/a.png`')).toEqual([['/work/out/a.png', '/repo/out/a.png']])
})

test('draws a picture named after its folder', async ($, on) => {
  on('env.get', (_, e) => ({ value: e.name === 'HOME' ? '/home/me' : '/tmp' }))
  on('session.cwd', () => ({ value: '/work' }))
  on('fs.stat', (_, e) => {
    if (e.path.endsWith('.png') && !e.path.startsWith('/repo/reports/') && !e.path.includes('claude-inline-')) throw new Error('fs.stat failed: ENOENT')
    return { value: { kind: 'file', size: 900, mtimeMs: 7, isLink: false, version: 1 } }
  })
  on('fs.read', () => ({ value: { base64: 'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAIAAACQd1PeAAAADElEQVR4nGP4z8AAAAMBAQDJ/pLvAAAAAElFTkSuQmCC' } }))
  on('fs.remove', () => ({ value: undefined }))
  on('process.run', () => ({
    value: { exitCode: 0, stdout: '  pixelWidth: 1600\n  pixelHeight: 1700\n', stderr: '', isStdoutTruncated: false, isStderrTruncated: false },
  }))

  const ui = await $.ui.mount(reply('It is in `/repo/reports/`: `map-1.png`.'))
  expect(await ui.find({ type: 'Button', key: '/repo/reports/map-1.png' })).toBeDefined()
  expect((await ui.find({ type: 'Image' }))?.props).toMatchObject({ alt: 'map-1.png' })
  await ui.unmount()
})

const sent = (tool: string, output: unknown, isErrored = false) =>
  ({
    plugin: 'inline-images',
    component: 'ToolResult',
    surface: 'terminal',
    requestId: 'sent',
    viewport: { columns: 100, rows: 40 },
    props: { tool_use_id: 'sent', tool, output, isErrored, onScreen: SEEN },
  }) as const

const attached = (...paths: string[]) => ({ attachments: paths.map(path => ({ path, size: 900, isImage: true })) })

test('draws the pictures Claude sends as files', async ($, on) => {
  on('env.get', (_, e) => ({ value: e.name === 'HOME' ? '/home/me' : '/tmp' }))
  on('session.cwd', () => ({ value: '/work' }))
  on('fs.stat', () => ({ value: { kind: 'file', size: 900, mtimeMs: 11, isLink: false, version: 1 } }))
  on('fs.read', () => ({ value: { base64: 'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAIAAACQd1PeAAAADElEQVR4nGP4z8AAAAMBAQDJ/pLvAAAAAElFTkSuQmCC' } }))
  on('fs.remove', () => ({ value: undefined }))
  on('process.run', () => ({
    value: { exitCode: 0, stdout: '  pixelWidth: 1600\n  pixelHeight: 1700\n', stderr: '', isStdoutTruncated: false, isStderrTruncated: false },
  }))

  const ui = await $.ui.mount(sent('SendUserFile', attached('/pics/tunnel one.png', '/pics/notes.pdf', '/pics/weather.png')))
  expect(await ui.find({ type: 'Button', key: '/pics/tunnel one.png' })).toBeDefined()
  expect(await ui.find({ type: 'Button', key: '/pics/weather.png' })).toBeDefined()
  expect(await ui.find({ type: 'Button', key: '/pics/notes.pdf' })).toBeUndefined()
  await ui.unmount()

  for (const other of [sent('Bash', attached('/pics/a.png')), sent('SendUserFile', 'refused', true), sent('SendUserFile', undefined)]) {
    const plain = await $.ui.mount(other)
    expect(await plain.find({ type: 'Image' })).toBeUndefined()
    await plain.unmount()
  }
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

test('a reply off screen keeps its room and sends no picture', async ($, on) => {
  const ran: string[][] = []
  on('env.get', (_, e) => ({ value: e.name === 'HOME' ? '/home/me' : '/tmp' }))
  on('session.cwd', () => ({ value: '/work' }))
  on('fs.stat', () => ({ value: { kind: 'file', size: 900, mtimeMs: 2, isLink: false, version: 1 } }))
  on('process.run', (_, e) => {
    ran.push([...e.argv])
    return { value: { exitCode: 0, stdout: '  pixelWidth: 1600\n  pixelHeight: 1700\n', stderr: '', isStdoutTruncated: false, isStderrTruncated: false } }
  })

  const ui = await $.ui.mount(reply('Saved /tmp/off.png', null))
  expect(await ui.find({ type: 'Image' })).toBeUndefined()
  const room = await ui.find({ type: 'Box', key: 'room:/tmp/off.png' })
  expect(room?.props).toMatchObject({ width: 40, height: 20 })
  expect(ran.some(argv => argv.includes('--out'))).toBe(false)
  await ui.unmount()
})

test('a picture over its share is made smaller until it fits', async ($, on) => {
  const sides: number[] = []
  on('env.get', (_, e) => ({ value: e.name === 'HOME' ? '/home/me' : '/tmp' }))
  on('session.cwd', () => ({ value: '/work' }))
  on('fs.stat', (_, e) => {
    const side = sides.at(-1) ?? 0
    return { value: { kind: 'file', size: e.path.includes('claude-inline-') ? side * side : 900, mtimeMs: 3, isLink: false, version: 1 } }
  })
  on('fs.read', () => ({ value: { base64: 'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAIAAACQd1PeAAAADElEQVR4nGP4z8AAAAMBAQDJ/pLvAAAAAElFTkSuQmCC' } }))
  on('fs.remove', () => ({ value: undefined }))
  on('process.run', (_, e) => {
    const at = e.argv.indexOf('-Z')
    if (at > 0) sides.push(Number(e.argv[at + 1]))
    return { value: { exitCode: 0, stdout: '  pixelWidth: 780\n  pixelHeight: 3000\n', stderr: '', isStdoutTruncated: false, isStderrTruncated: false } }
  })

  const ui = await $.ui.mount(reply('Saved /tmp/tall.png'))
  expect(await ui.find({ type: 'Image' })).toBeDefined()
  expect(sides[0]).toBe(680)
  expect((sides.at(-1) ?? 0) ** 2).toBeLessThanOrEqual(100_000)
  expect(sides.length).toBeLessThanOrEqual(3)
  await ui.unmount()
})

type On = Parameters<TestBody>[1]

const shrinking = (on: On, mtimeMs: number, palette: () => number) => {
  const ran: string[][] = []
  let size = 0
  on('env.get', (_, e) => ({ value: e.name === 'HOME' ? '/home/me' : '/tmp' }))
  on('session.cwd', () => ({ value: '/work' }))
  on('fs.stat', (_, e) => ({ value: { kind: 'file', size: e.path.includes('claude-inline-') ? size : 900, mtimeMs, isLink: false, version: 1 } }))
  on('fs.read', () => ({ value: { base64: 'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAIAAACQd1PeAAAADElEQVR4nGP4z8AAAAMBAQDJ/pLvAAAAAElFTkSuQmCC' } }))
  on('fs.remove', () => ({ value: undefined }))
  on('process.run', (_, e) => {
    ran.push([...e.argv])
    const at = e.argv.indexOf('-Z')
    if (at > 0) size = Number(e.argv[at + 1]) ** 2
    if (e.argv[1] === 'png-palette') size *= palette()
    return { value: { exitCode: 0, stdout: '  pixelWidth: 1000\n  pixelHeight: 600\n', stderr: '', isStdoutTruncated: false, isStderrTruncated: false } }
  })
  return ran
}

test('fewer colors come before fewer pixels', async ($, on) => {
  const ran = shrinking(on, 4, () => 0.05)
  const ui = await $.ui.mount(reply('Saved /tmp/wide.png'))
  expect(await ui.find({ type: 'Image' })).toBeDefined()
  expect(ran.filter(argv => argv.includes('-Z')).length).toBe(1)
  expect(ran.filter(argv => argv[1] === 'png-palette').length).toBe(1)
  await ui.unmount()
})

test('without claude-switcher a picture still shrinks to its share', async ($, on) => {
  const ran = shrinking(on, 5, () => {
    throw new Error('ENOENT')
  })
  const ui = await $.ui.mount(reply('Saved /tmp/wide.png'))
  expect(await ui.find({ type: 'Image' })).toBeDefined()
  expect(ran.filter(argv => argv.includes('-Z')).length).toBeGreaterThan(1)
  await ui.unmount()
})

test('without the Mac tools claude-switcher measures and shrinks', async ($, on) => {
  const ran: string[][] = []
  on('env.get', (_, e) => ({ value: e.name === 'HOME' ? '/home/me' : '/tmp' }))
  on('session.cwd', () => ({ value: '/work' }))
  on('fs.stat', (_, e) => {
    if (e.path === '/usr/bin/sips') throw new Error('fs.stat failed: ENOENT')
    return { value: { kind: 'file', size: 900, mtimeMs: 6, isLink: false, version: 1 } }
  })
  on('fs.read', () => ({ value: { base64: 'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAIAAACQd1PeAAAADElEQVR4nGP4z8AAAAMBAQDJ/pLvAAAAAElFTkSuQmCC' } }))
  on('fs.remove', () => ({ value: undefined }))
  on('process.run', (_, e) => {
    ran.push([...e.argv])
    return { value: { exitCode: 0, stdout: e.argv.length === 3 ? '1600 1700\n' : '', stderr: '', isStdoutTruncated: false, isStderrTruncated: false } }
  })

  const ui = await $.ui.mount(reply('Saved /tmp/a.jpg'))
  const image = await ui.find({ type: 'Image' })
  expect(image?.props).toMatchObject({ alt: 'a.jpg', columns: 40, rows: 20 })
  expect(ran.map(argv => argv.slice(0, 4))).toEqual([
    ['claude-switcher', 'thumbnail', '/tmp/a.jpg'],
    ['claude-switcher', 'thumbnail', '/tmp/a.jpg', '680'],
  ])
  await ui.unmount()
})

const PNG = 'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAIAAACQd1PeAAAADElEQVR4nGP4z8AAAAMBAQDJ/pLvAAAAAElFTkSuQmCC'

const moving = (on: On, mtimeMs: number, size = '640 480 3.00', frames = 2) => {
  const spawned: string[][] = []
  on('env.get', (_, e) => ({ value: e.name === 'HOME' ? '/home/me' : '/tmp' }))
  on('session.cwd', () => ({ value: '/work' }))
  on('fs.stat', () => ({ value: { kind: 'file', size: 900, mtimeMs, isLink: false, version: 1 } }))
  on('process.run', (_, e) => {
    const stdout = e.argv[1] === 'video-probe' ? `${size}\n` : e.argv[1] === 'video-frames' ? `0.00 ${PNG}\n` : ''
    return { value: { exitCode: 0, stdout, stderr: '', isStdoutTruncated: false, isStderrTruncated: false } }
  })
  on('process.spawn', async function* (_, e) {
    spawned.push([...e.argv])
    yield { stream: 'stdout' as const, text: `0.00 ${PNG}\n0.10 ${PNG.slice(0, 9)}` }
    yield { stream: 'stdout' as const, text: `${PNG.slice(9)}\n` }
    for (let i = 2; i < frames; i++) yield { stream: 'stdout' as const, text: `0.${i}0 ${PNG}\n` }
    return { value: { code: 0, signal: null } }
  })
  return spawned
}

test('a GIF plays by itself and keeps its size', async ($, on) => {
  const spawned = moving(on, 20)
  const ui = await $.ui.mount(reply('Saved /tmp/a.gif'))
  const image = await ui.find({ type: 'Image' })
  expect(image?.props).toMatchObject({ alt: 'a.gif', columns: 40, rows: 14 })
  expect(spawned).toEqual([['claude-switcher', 'video-frames', '/tmp/a.gif', '640', '480', '0', '3']])
  await ui.unmount()
})

test('a video waits for a click', async ($, on) => {
  const spawned = moving(on, 21, '1920 1080 65.20')
  const ui = await $.ui.mount(reply('Saved /tmp/a.mp4'))
  expect(await ui.find({ type: 'Image' })).toBeDefined()
  expect(spawned).toEqual([])
  await ui.press({ key: '/tmp/a.mp4' })
  expect(spawned).toEqual([['claude-switcher', 'video-frames', '/tmp/a.mp4', '640', '360', '0', '1']])
  await ui.unmount()
})

test('nothing plays off screen', async ($, on) => {
  const spawned = moving(on, 22)
  const ui = await $.ui.mount(reply('Saved /tmp/b.gif', null))
  expect(await ui.find({ type: 'Image' })).toBeUndefined()
  expect(spawned).toEqual([])
  await ui.unmount()
})

test('a terminal that refuses frames is not asked again and again', async ($, on) => {
  const spawned = moving(on, 23, '640 480 3.00', 20)
  let asked = 0
  on('ui.blit', () => {
    asked++
    return { deny: 'no placeholder images' }
  })
  const ui = await $.ui.mount(reply('Saved /tmp/c.gif'))
  for (let i = 0; i < 100; i++) await ui.find({ type: 'Image' })
  expect(spawned.length).toBe(1)
  expect(asked).toBeLessThanOrEqual(5)
  await ui.unmount()
})
