import type { EngineInterface } from 'claude-code'

const KEPT = 48
const MAX_PLAYING = 2
const GIF_PLAYS = 3
const TYPING_HOLD_MS = 400
const MAX_REFUSED = 5

export type Clip = { path: string; width: number; height: number; seconds: number }

type Play = { state: 'waiting' | 'playing' | 'paused' | 'refused' | 'done'; at: number; frame?: string; run: number; isSeen: boolean }

const plays = new Map<string, Play>()

export const isGif = (path: string) => /\.gif$/i.test(path)

export const isMoving = (path: string) => /\.(gif|mp4|m4v|mov|webm|mkv|avi)$/i.test(path)

export const playOf = (key: string, path: string): Play => {
  const play = plays.get(key) ?? { state: isGif(path) ? 'waiting' : 'paused', at: 0, run: 0, isSeen: false }
  plays.delete(key)
  plays.set(key, play)
  for (const [old, { state }] of [...plays].slice(0, -KEPT)) if (state !== 'playing') plays.delete(old)

  return play
}

export const seen = (play: Play, isSeen: boolean) => {
  play.isSeen = isSeen
  if (!isSeen && play.state === 'refused') play.state = 'waiting'
}

const playing = () => [...plays.values()].filter(play => play.state === 'playing')

export async function probe($: EngineInterface, path: string): Promise<Clip | undefined> {
  const asked = await $.process.run(['claude-switcher', 'video-probe', path])
  const [width = 0, height = 0, seconds = 0] = asked.stdout.trim().split(' ').map(Number)

  return asked.exitCode === 0 && width > 0 && height > 0 ? { path, width, height, seconds } : undefined
}

export async function still($: EngineInterface, path: string, width: number, height: number): Promise<string | undefined> {
  const made = await $.process.run(['claude-switcher', 'video-frames', path, String(width), String(height), '0', '0'])

  return made.exitCode === 0 ? made.stdout.trim().split(' ')[1] : undefined
}

type Site = { requestId: string; key: string; path: string; width: number; height: number }

async function stream($: EngineInterface, { requestId, key, path, width, height }: Site, play: Play, run: number) {
  const argv = ['claude-switcher', 'video-frames', path, String(width), String(height), String(play.at), String(isGif(path) ? GIF_PLAYS : 1)]
  let rest = ''
  let draft: string | undefined
  let heldUntil = 0
  let refused = 0
  for await (const { stream: from, text } of $.process.spawn({ argv })) {
    if (play.run !== run) return
    if (from !== 'stdout') continue
    const lines = (rest + text).split('\n')
    rest = lines.pop() ?? ''
    const [at, png] = lines.at(-1)?.split(' ') ?? []
    if (!at || !png) continue
    const { text: typed } = await $.prompt.read()
    const now = Date.now()
    if (draft !== undefined && typed !== draft) heldUntil = now + TYPING_HOLD_MS
    draft = typed
    if (now < heldUntil) continue
    const { deny } = await $.ui.blit({ requestId, key, source: { png } })
    if (play.run !== run) return
    if (deny) {
      if (play.isSeen && ++refused < MAX_REFUSED) continue
      play.state = play.isSeen ? 'refused' : 'waiting'
      return
    }
    refused = 0
    play.at = Number(at)
    play.frame = png
  }
  play.state = 'done'
  play.at = 0
}

export function start($: EngineInterface, site: Site, play: Play, asked: boolean) {
  if (play.state === 'playing' || (play.state === 'refused' && !asked)) return
  if (!asked && playing().length >= MAX_PLAYING) return
  if (asked) for (const other of playing().slice(MAX_PLAYING - 1)) pause(other)
  const run = ++play.run
  play.state = 'playing'
  void stream($, site, play, run)
    .catch(() => {
      if (play.run === run) play.state = 'done'
    })
    .finally(() => $.ui.invalidate('ui.render'))
}

export const pause = (play: Play) => {
  play.run++
  play.state = 'paused'
}
