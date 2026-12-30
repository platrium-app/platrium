import {
  File,
  FileArchive,
  FileAudio,
  FileCode,
  FileImage,
  FileSpreadsheet,
  FileText,
  FileType,
  FileVideo,
  Presentation,
  type LucideIcon,
} from "lucide-react"
import type { ItemColor } from "@/graphql/graphql"
import { splitFileName } from "./fileName"

export interface FileKind {
  icon: LucideIcon
  color: ItemColor
}

const OTHER: FileKind = { icon: File, color: "GRAY" }

/** The first match counts, so a kind comes before others whose types contain its words. */
const KINDS: (FileKind & { extensions: string; mimeTypes: RegExp })[] = [
  { icon: FileImage, color: "PURPLE", extensions: "png jpg jpeg gif webp svg bmp ico heic heif avif tif tiff", mimeTypes: /^image\// },
  { icon: FileVideo, color: "PINK", extensions: "mp4 webm mkv mov avi m4v", mimeTypes: /^video\// },
  { icon: FileAudio, color: "ORANGE", extensions: "mp3 wav ogg flac m4a aac", mimeTypes: /^audio\// },
  { icon: FileType, color: "RED", extensions: "pdf", mimeTypes: /pdf/ },
  { icon: FileSpreadsheet, color: "GREEN", extensions: "xls xlsx ods csv tsv numbers", mimeTypes: /spreadsheet|excel|csv/ },
  { icon: Presentation, color: "YELLOW", extensions: "ppt pptx odp key", mimeTypes: /presentation|powerpoint/ },
  { icon: FileText, color: "BLUE", extensions: "doc docx odt rtf pages", mimeTypes: /word|opendocument\.text|rtf/ },
  { icon: FileArchive, color: "ORANGE", extensions: "zip tar gz rar 7z bz2 xz", mimeTypes: /zip|x-tar|compressed|archive/ },
  {
    icon: FileCode,
    color: "TEAL",
    extensions: "js ts tsx jsx rs go py c cpp h java rb sh swift kt html css json xml yaml yml toml sql",
    mimeTypes: /json|javascript|typescript|xml|html|css/,
  },
  { icon: FileText, color: "GRAY", extensions: "txt md log", mimeTypes: /^text\// },
]

const BY_EXTENSION = new Map(KINDS.flatMap((kind) => kind.extensions.split(" ").map((e) => [e, kind] as const)))

/**
 * What to show for a file. Its extension says more than its type, which comes from the first
 * bytes: a Word document starts like any other zip file.
 */
export function fileKind(name?: string, mimeType?: string | null): FileKind {
  const extension = splitFileName(name ?? "")[1].slice(1).toLowerCase()
  const type = mimeType?.toLowerCase() ?? ""
  return BY_EXTENSION.get(extension) ?? KINDS.find((kind) => kind.mimeTypes.test(type)) ?? OTHER
}
