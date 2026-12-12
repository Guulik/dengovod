import { createHash } from 'node:crypto'
import { readdirSync, readFileSync } from 'node:fs'
import { join, relative } from 'node:path'

// Every public build generation gets its own precache. Keep older generations:
// another tab can still be running their JS after a user accepts an update here.
export function shellBuildId(root: string): string {
  const hash = createHash('sha256')
  const files: string[] = []
  const visit = (directory: string) => {
    for (const entry of readdirSync(directory, { withFileTypes: true })) {
      const path = join(directory, entry.name)
      if (entry.isDirectory()) { if (entry.name !== 'test') visit(path) }
      else if (!/\.(?:test|business\.test)\.[jt]sx?$/.test(entry.name)) files.push(path)
    }
  }
  visit(join(root, 'src'))
  visit(join(root, 'public'))
  for (const file of ['index.html', 'package.json', 'package-lock.json', 'vite.config.ts', 'pwa-build.ts']) files.push(join(root, file))
  for (const path of files.sort()) hash.update(relative(root, path).replaceAll('\\', '/')).update(readFileSync(path))
  hash.update(process.env.PWA_BUILD_ID ?? '')
  return hash.digest('hex').slice(0, 20)
}
