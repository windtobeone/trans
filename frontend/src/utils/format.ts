export function formatBytes(bytes: number): string {
  if (!Number.isFinite(bytes) || bytes <= 0) return '0 B'
  const units = ['B', 'KB', 'MB', 'GB', 'TB']
  let idx = 0
  let val = bytes
  while (val >= 1024 && idx < units.length - 1) {
    val /= 1024
    idx++
  }
  const fixed = idx === 0 ? 0 : val >= 100 ? 1 : 2
  return `${val.toFixed(fixed)} ${units[idx]}`
}

export function formatSpeed(bytesPerSec: number): string {
  if (!Number.isFinite(bytesPerSec) || bytesPerSec <= 0) return '0 B/s'
  return `${formatBytes(bytesPerSec)}/s`
}

export function formatTime(unixSec: number): string {
  if (!unixSec) return '-'
  const d = new Date(unixSec * 1000)
  const pad = (n: number) => String(n).padStart(2, '0')
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())} ${pad(d.getHours())}:${pad(d.getMinutes())}`
}

export function formatDuration(seconds: number): string {
  if (!Number.isFinite(seconds) || seconds <= 0) return '即将完成'
  const s = Math.ceil(seconds)
  if (s < 60) return `${s}s`
  const m = Math.floor(s / 60)
  const remS = s % 60
  if (m < 60) return `${m}m ${remS}s`
  const h = Math.floor(m / 60)
  const remM = m % 60
  return `${h}h ${remM}m`
}

const FILE_TYPE_LABELS: Record<string, string> = {
  zip: 'zip压缩包',
  rar: 'rar压缩包',
  '7z': '7z压缩包',
  tar: 'tar归档',
  gz: 'gz压缩包',
  tgz: 'tgz压缩包',
  png: 'png图片',
  jpg: 'jpg图片',
  jpeg: 'jpeg图片',
  webp: 'webp图片',
  gif: 'gif动图',
  svg: 'svg矢量图',
  mp4: 'mp4视频',
  mkv: 'mkv视频',
  mov: 'mov视频',
  mp3: 'mp3音频',
  wav: 'wav音频',
  pdf: 'PDF文档',
  doc: 'Word文档',
  docx: 'Word文档',
  xls: 'Excel表格',
  xlsx: 'Excel表格',
  ppt: 'PPT演示',
  pptx: 'PPT演示',
  txt: '文本文档',
  md: 'Markdown文档',
  json: 'JSON文件',
  csv: 'CSV表格',
  iso: 'ISO镜像',
  img: '磁盘镜像',
  exe: '可执行程序',
  dmg: 'macOS镜像',
  apk: 'Android安装包',
}

export function formatFileType(filename: string): string {
  const idx = filename.lastIndexOf('.')
  if (idx <= 0 || idx === filename.length - 1) return '文件'
  const ext = filename.slice(idx + 1).toLowerCase()
  return FILE_TYPE_LABELS[ext] || `${ext.toUpperCase()}文件`
}
