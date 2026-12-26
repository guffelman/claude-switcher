const EXT = '(?:png|jpe?g|gif|webp|heic|heif|tiff?|bmp|svg|mp4|m4v|mov|webm|mkv|avi)'
const QUOTED = new RegExp(`\`([^\`\\n]+\\.${EXT})\`|"([^"\\n]+\\.${EXT})"|\\]\\(<?([^)>\\n]+\\.${EXT})>?\\)`, 'gi')
const BARE = new RegExp(`(?:^|[\\s(\\[*_:])((?:file://|~/|\\.{0,2}/)?[^\\s\`"'()<>\\[\\]*:]+\\.${EXT})(?![\\w/-]|\\.\\w)`, 'gim')

const decoded = (path: string) => {
  try {
    return decodeURIComponent(path)
  } catch {
    return path
  }
}

export const imagePaths = (text: string, cwd: string, home: string): string[] => {
  const found: { at: number; path: string }[] = []
  const rest = text.replace(QUOTED, (whole, code, quoted, link, at: number) => {
    found.push({ at, path: code ?? quoted ?? decoded(link) })
    return ' '.repeat(whole.length)
  })
  for (const match of rest.matchAll(BARE)) {
    found.push({ at: match.index, path: match[1] ?? '' })
  }

  const paths = found
    .sort((a, b) => a.at - b.at)
    .map(({ path }) => (path.startsWith('file://') ? decoded(path.replace(/^file:\/\/[^/]*/, '')) : path))
    .filter(path => path !== '' && !/^[a-z][a-z0-9+.-]*:/i.test(path) && !path.startsWith('//'))
    .map(path => {
      if (path.startsWith('~/')) return `${home}${path.slice(1)}`
      return path.startsWith('/') ? path : `${cwd}/${path.replace(/^\.\//, '')}`
    })

  return [...new Set(paths)]
}
