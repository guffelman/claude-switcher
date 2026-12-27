const EXT = '(?:png|jpe?g|gif|webp|heic|heif|tiff?|bmp|svg|mp4|m4v|mov|webm|mkv|avi)'
const QUOTED = new RegExp(`\`([^\`\\n]+\\.${EXT})\`|"([^"\\n]+\\.${EXT})"|\\]\\(<?([^)>\\n]+\\.${EXT})>?\\)`, 'gi')
const BARE = new RegExp(`(?:^|[\\s(\\[*_:])((?:file://|~/|\\.{0,2}/)?[^\\s\`"'()<>\\[\\]*:]+\\.${EXT})(?![\\w/-]|\\.\\w)`, 'gim')
const QUOTED_FOLDER = /`([^`\n]*\/[^`\n]*)`|"([^"\n]*\/[^"\n]*)"/g
const BARE_FOLDER = /(?:^|[\s(\[*_:])((?:~\/|\/(?!\/))[^\s`"'()<>\[\]*:]*)/gm
const MAX_FOLDERS = 8
const PICTURE = new RegExp(`\\.${EXT}$`, 'i')

const decoded = (path: string) => {
  try {
    return decodeURIComponent(path)
  } catch {
    return path
  }
}

const isAddress = (path: string) => /^[a-z][a-z0-9+.-]*:/i.test(path) || path.startsWith('//')

const blank = (whole: string) => ' '.repeat(whole.length)

type Named = { at: number; path: string }

export const imagePaths = (text: string, cwd: string, home: string): string[][] => {
  const absolute = (path: string) => {
    if (path.startsWith('~/')) return `${home}${path.slice(1)}`
    return path.startsWith('/') ? path : `${cwd}/${path.replace(/^\.\//, '')}`
  }

  const found: Named[] = []
  const unquoted = text.replace(QUOTED, (whole, code, quoted, link, at: number) => {
    found.push({ at, path: code ?? quoted ?? decoded(link) })
    return blank(whole)
  })
  const rest = unquoted.replace(BARE, (whole, path, at: number) => {
    found.push({ at, path })
    return blank(whole)
  })
  const pictures = found
    .sort((a, b) => a.at - b.at)
    .map(({ at, path }) => ({ at, path: path.startsWith('file://') ? decoded(path.replace(/^file:\/\/[^/]*/, '')) : path }))
    .filter(({ path }) => path !== '' && !isAddress(path))

  const folders: Named[] = pictures
    .filter(({ path }) => /^~?\//.test(path))
    .map(({ at, path }) => ({ at, path: path.slice(0, path.lastIndexOf('/')) }))
  const loose = rest.replace(QUOTED_FOLDER, (whole, code, quoted, at: number) => {
    folders.push({ at, path: code ?? quoted })
    return blank(whole)
  })
  for (const match of loose.matchAll(BARE_FOLDER)) {
    folders.push({ at: match.index, path: (match[1] ?? '').replace(/[.,;!?]+$/, '') })
  }
  const named = folders
    .filter(({ path }) => !isAddress(path))
    .sort((a, b) => a.at - b.at)
    .map(({ at, path }) => ({ at, path: absolute(path).replace(/\/+$/, '') }))

  const places = pictures.map(({ at, path }) => {
    if (/^~?\//.test(path)) return [absolute(path)]
    const name = path.replace(/^\.\//, '')
    const before = named.filter(folder => folder.at < at).reverse()
    const after = named.filter(folder => folder.at > at)
    const inside = (folder: Named) => `${folder.path}/${name}`
    const near = before.slice(0, MAX_FOLDERS).map(inside)
    const far = after.slice(0, MAX_FOLDERS).map(inside)
    const here = absolute(path)

    return [...new Set(path.includes('/') ? [here, ...near, ...far] : [...near, here, ...far])]
  })

  return [...new Map(places.map(place => [place.join('\n'), place])).values()]
}

export const sentPaths = (output: unknown): string[][] => {
  const { attachments } = (output ?? {}) as { attachments?: unknown }
  if (!Array.isArray(attachments)) return []

  return attachments.flatMap(({ path }: { path?: unknown }) => (typeof path === 'string' && path.startsWith('/') && PICTURE.test(path) ? [[path]] : []))
}
