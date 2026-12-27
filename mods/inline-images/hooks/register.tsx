import type { EngineInterface, Register, RenderInputOf, RenderElement } from 'claude-code'

import { imagePaths, sentPaths } from './paths'
import { isGif, isMoving, pause, playOf, probe, seen, start, still } from './player'

const MAX_IMAGES = 4
// Inside tmux Claude Code sends every mounted picture again each time the window gains focus, and typing waits
// behind those bytes, so only pictures on screen are mounted and each one is kept small.
const MAX_BYTES = 100_000
const MAX_ROWS = 20
const MAX_COLUMNS = 72
const CELL = { width: 16, height: 34 }
const TRIES = 5
const KEPT = 48

const TURNS: Record<number, number> = { 3: 180, 6: 90, 8: 270 }
const ORIENTATION = `ObjC.import('ImageIO')
function run([path]) {
  const source = $.CGImageSourceCreateWithURL($.NSURL.fileURLWithPath(path), $())
  const info = ObjC.castRefToObject($.CGImageSourceCopyPropertiesAtIndex(source, 0, $()))
  return ObjC.unwrap(info.objectForKey('Orientation')) || 1
}`

type Shape = { path: string; width: number; height: number; turn: number; mac: boolean; seconds?: number }

const MOVING_SIDE = 640

const frameSize = ({ width, height }: Shape) => {
  const scale = Math.min(1, MOVING_SIDE / Math.max(width, height))

  return { width: Math.max(1, Math.round(width * scale)), height: Math.max(1, Math.round(height * scale)) }
}

const clock = (seconds: number) => `${Math.floor(seconds / 60)}:${String(Math.floor(seconds % 60)).padStart(2, '0')}`

const turnOf = async ($: EngineInterface, path: string) => {
  if (!/\.(jpe?g|hei[cf]|tiff?)$/i.test(path)) return 0
  const asked = await $.process.run(['/usr/bin/osascript', '-l', 'JavaScript', '-e', ORIENTATION, path])

  return TURNS[Number(asked.stdout)] ?? 0
}

const measureElsewhere = async ($: EngineInterface, path: string): Promise<Shape | undefined> => {
  const asked = await $.process.run(['claude-switcher', 'thumbnail', path])
  const [width = 0, height = 0] = asked.stdout.trim().split(' ').map(Number)

  return width > 0 && height > 0 ? { path, width, height, turn: 0, mac: false } : undefined
}

const measure = async ($: EngineInterface, path: string): Promise<Shape | undefined> => {
  const mac = await $.fs.stat('/usr/bin/sips').catch(() => undefined)
  if (isMoving(path)) {
    const clip = await probe($, path).catch(() => undefined)
    if (clip && (clip.seconds > 0.2 || !isGif(path))) return { ...clip, turn: 0, mac: mac !== undefined }
    if (!isGif(path)) return undefined
  }
  if (!mac) return measureElsewhere($, path)

  const asked = await $.process.run(['/usr/bin/sips', '-g', 'pixelWidth', '-g', 'pixelHeight', path])
  const width = Number(/pixelWidth: ([\d.]+)/.exec(asked.stdout)?.[1])
  const height = Number(/pixelHeight: ([\d.]+)/.exec(asked.stdout)?.[1])
  if (!(width > 0 && height > 0)) return undefined

  const turn = await turnOf($, path)
  return turn % 180 === 0 ? { path, width, height, turn, mac: true } : { path, width: height, height: width, turn, mac: true }
}

const encode = async ($: EngineInterface, shape: Shape): Promise<string | undefined> => {
  const { path, width, height, turn, mac, seconds } = shape
  if (seconds !== undefined) {
    const size = frameSize(shape)
    return still($, path, size.width, size.height)
  }
  const temp = ((await $.env.get('TMPDIR')) ?? '/tmp').replace(/\/$/, '')
  const copy = `${temp}/claude-inline-${crypto.randomUUID()}.png`
  const drawn = Math.min(1, (MAX_COLUMNS * CELL.width) / width, (MAX_ROWS * CELL.height) / height)
  let side = Math.ceil(Math.max(width, height) * drawn)
  try {
    for (let tries = 0; tries < TRIES; tries++) {
      const made = await $.process.run(
        mac
          ? ['/usr/bin/sips', '-s', 'format', 'png', '-r', String(turn), '-Z', String(side), path, '--out', copy]
          : ['claude-switcher', 'thumbnail', path, String(side), copy],
      )
      if (made.exitCode !== 0) return undefined
      let { size } = await $.fs.stat(copy)
      if (size > MAX_BYTES) {
        await $.process.run(['claude-switcher', 'png-palette', copy]).catch(() => undefined)
        size = (await $.fs.stat(copy)).size
      }
      if (size <= MAX_BYTES) return (await $.fs.read(copy, { as: 'bytes' })).base64
      side = Math.max(1, Math.floor(side * Math.min(0.9, Math.sqrt(MAX_BYTES / size) * 0.95)))
    }
  } finally {
    await $.fs.remove(copy).catch(() => undefined)
  }

  return undefined
}

const fit = ({ width, height }: Shape, room: number) => {
  const wide = width / CELL.width
  const tall = height / CELL.height
  const scale = Math.min(1, Math.min(MAX_COLUMNS, room) / wide, MAX_ROWS / tall)

  return { columns: Math.max(1, Math.round(wide * scale)), rows: Math.max(1, Math.round(tall * scale)) }
}

const remembered = <T,>() => {
  const held = new Map<string, Promise<T | undefined>>()

  return (key: string, make: () => Promise<T | undefined>) => {
    const value = held.get(key) ?? make().catch(() => undefined)
    held.delete(key)
    held.set(key, value)
    for (const old of [...held.keys()].slice(0, -KEPT)) held.delete(old)

    return value
  }
}

const firstFile = async ($: EngineInterface, place: string[]) => {
  for (const path of place) {
    const stat = await $.fs.stat(path).catch(() => undefined)
    if (stat?.kind === 'file') return { path, key: `${path}\n${stat.mtimeMs}\n${stat.size}` }
  }

  return undefined
}

const shapes = remembered<Shape>()
const pngs = remembered<string>()

type Row = RenderInputOf<'AssistantMessage' | 'ToolResult', 'terminal'>

const withPictures = async ($: EngineInterface, e: Row, reply: RenderElement, places: string[][]) => {
  const files = await Promise.all(places.map(place => firstFile($, place)))
  const shown = [...new Map(files.flatMap(file => (file ? [[file.path, file] as const] : []))).values()]
  const drawn = (
    await Promise.all(
      shown.slice(0, MAX_IMAGES).map(async ({ path, key }) => {
        const shape = await shapes(key, () => measure($, path))
        if (!shape) return undefined
        const play = shape.seconds === undefined ? undefined : playOf(`${e.requestId}\n${key}`, path)
        if (play) seen(play, Boolean(e.props.onScreen))
        if (!e.props.onScreen) return { shape, play, png: undefined }
        const png = play?.frame ?? (await pngs(key, () => encode($, shape)))
        return png ? { shape, play, png } : undefined
      }),
    )
  ).filter(found => found !== undefined)
  if (drawn.length === 0) return reply

  const { Box, Button, Image, Text } = $.ui.resolve(e)
  const room = (e.viewport?.columns ?? 80) - 6

  return (
    <Box flexDirection="column">
      {reply}
      {drawn.map(({ shape, play, png }) => {
        const { path, mac, seconds } = shape
        const { columns, rows } = fit(shape, room)
        if (!png) return <Box key={`room:${path}`} width={columns} height={rows + (play && !isGif(path) ? 1 : 0)} />

        const site = { requestId: e.requestId, key: `moving:${path}`, path, ...frameSize(shape) }
        if (play?.state === 'waiting') start($, site, play, false)
        if (play && !isGif(path)) {
          const label = play.state === 'playing' ? '❚❚ pause' : play.state === 'done' ? '▶ again' : '▶ play'
          return (
            <Box key={path} flexDirection="column">
              <Button
                key={path}
                plain
                onPress={() => {
                  if (play.state === 'playing') pause(play)
                  else start($, site, play, true)
                  $.ui.invalidate('ui.render')
                }}
              >
                <Box flexDirection="column">
                  <Image key={site.key} source={{ png }} alt={path.slice(path.lastIndexOf('/') + 1)} columns={columns} rows={rows} />
                  <Text dimColor>{`${label} · ${clock(seconds ?? 0)}`}</Text>
                </Box>
              </Button>
            </Box>
          )
        }

        const picture = <Image {...(play ? { key: site.key } : {})} source={{ png }} alt={path.slice(path.lastIndexOf('/') + 1)} columns={columns} rows={rows} />
        if (!mac) return <Box key={path}>{picture}</Box>

        return (
          <Button
            key={path}
            plain
            onPress={async () => {
              await $.process.run(['/usr/bin/open', '-a', 'Preview', path])
            }}
          >
            <Box flexDirection="column">
              {picture}
            </Box>
          </Button>
        )
      })}
    </Box>
  )
}

export const register: Register = on => {
  on('ui.render', { component: 'AssistantMessage', surface: 'terminal' }, async ($, e, next) => {
    const reply = await next(e)
    if (!/\.\w{3,4}/.test(e.props.text)) return reply
    const home = (await $.env.get('HOME')) ?? ''

    return withPictures($, e, reply, imagePaths(e.props.text, await $.session.cwd(), home))
  })
  on('ui.render', { component: 'ToolResult', surface: 'terminal' }, async ($, e, next) => {
    const reply = await next(e)
    if (e.props.tool !== 'SendUserFile' || e.props.isErrored) return reply

    return withPictures($, e, reply, sentPaths(e.props.output))
  })
}
