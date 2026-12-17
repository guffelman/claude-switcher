import type { EngineInterface, Register } from 'claude-code'

import { imagePaths } from './paths'

const MAX_IMAGES = 4
const MAX_BYTES = 2_000_000
const MAX_ROWS = 20
const MAX_COLUMNS = 72
const CELL = { width: 16, height: 34 }
const SIDES = [1200, 800, 560, 400, 280]
const KEPT = 24

const TURNS: Record<number, number> = { 3: 180, 6: 90, 8: 270 }
const ORIENTATION = `ObjC.import('ImageIO')
function run([path]) {
  const source = $.CGImageSourceCreateWithURL($.NSURL.fileURLWithPath(path), $())
  const info = ObjC.castRefToObject($.CGImageSourceCopyPropertiesAtIndex(source, 0, $()))
  return ObjC.unwrap(info.objectForKey('Orientation')) || 1
}`

type Picture = { path: string; png: string; width: number; height: number }

const turnOf = async ($: EngineInterface, path: string) => {
  if (!/\.(jpe?g|hei[cf]|tiff?)$/i.test(path)) return 0
  const asked = await $.process.run(['/usr/bin/osascript', '-l', 'JavaScript', '-e', ORIENTATION, path])

  return TURNS[Number(asked.stdout)] ?? 0
}

const load = async ($: EngineInterface, path: string, maxBytes: number): Promise<Picture | undefined> => {
  const asked = await $.process.run(['/usr/bin/sips', '-g', 'pixelWidth', '-g', 'pixelHeight', path])
  const width = Number(/pixelWidth: ([\d.]+)/.exec(asked.stdout)?.[1])
  const height = Number(/pixelHeight: ([\d.]+)/.exec(asked.stdout)?.[1])
  if (!(width > 0 && height > 0)) return undefined

  const turn = await turnOf($, path)
  const shape = turn % 180 === 0 ? { width, height } : { width: height, height: width }
  const temp = ((await $.env.get('TMPDIR')) ?? '/tmp').replace(/\/$/, '')
  const longest = Math.ceil(Math.max(width, height))
  const copy = `${temp}/claude-inline-${crypto.randomUUID()}.png`
  try {
    for (const side of SIDES) {
      const size = String(Math.min(side, longest))
      const made = await $.process.run(['/usr/bin/sips', '-s', 'format', 'png', '-r', String(turn), '-Z', size, path, '--out', copy])
      if (made.exitCode !== 0) return undefined
      if ((await $.fs.stat(copy)).size <= maxBytes) {
        const { base64 } = await $.fs.read(copy, { as: 'bytes' })
        return { path, png: base64, ...shape }
      }
    }
  } finally {
    await $.fs.remove(copy).catch(() => undefined)
  }

  return undefined
}

const fit = ({ width, height }: Picture, room: number) => {
  const wide = width / CELL.width
  const tall = height / CELL.height
  const scale = Math.min(1, Math.min(MAX_COLUMNS, room) / wide, MAX_ROWS / tall)

  return { columns: Math.max(1, Math.round(wide * scale)), rows: Math.max(1, Math.round(tall * scale)) }
}

const pictures = new Map<string, Promise<Picture | undefined>>()

const picture = async ($: EngineInterface, path: string, maxBytes: number) => {
  const stat = await $.fs.stat(path).catch(() => undefined)
  if (stat?.kind !== 'file') return undefined

  const key = `${path}\n${stat.mtimeMs}\n${stat.size}\n${maxBytes}`
  const loading = pictures.get(key) ?? load($, path, maxBytes).catch(() => undefined)
  pictures.delete(key)
  pictures.set(key, loading)
  for (const old of [...pictures.keys()].slice(0, -KEPT)) pictures.delete(old)

  return loading
}

export const register: Register = on => {
  on('ui.render', { component: 'AssistantMessage', surface: 'terminal' }, async ($, e, next) => {
    const reply = await next(e)
    if (!/\.\w{3,4}/.test(e.props.text)) return reply

    const home = (await $.env.get('HOME')) ?? ''
    const paths = imagePaths(e.props.text, await $.session.cwd(), home)
    const stats = await Promise.all(paths.map(path => $.fs.stat(path).catch(() => undefined)))
    const shown = paths.filter((_, i) => stats[i]?.kind === 'file').slice(0, MAX_IMAGES)
    const budget = Math.floor(MAX_BYTES / Math.max(1, shown.length))
    const drawn = (await Promise.all(shown.map(path => picture($, path, budget)))).filter(found => found !== undefined)
    if (drawn.length === 0) return reply

    const { Box, Button, Image } = $.ui.resolve(e)
    const room = (e.viewport?.columns ?? 80) - 6

    return (
      <Box flexDirection="column">
        {reply}
        {drawn.map(found => (
          <Button
            key={found.path}
            plain
            onPress={async () => {
              await $.process.run(['/usr/bin/open', '-a', 'Preview', found.path])
            }}
          >
            <Box flexDirection="column">
              <Image source={{ png: found.png }} alt={found.path.slice(found.path.lastIndexOf('/') + 1)} {...fit(found, room)} />
            </Box>
          </Button>
        ))}
      </Box>
    )
  })
}
