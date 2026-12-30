import type { ItemColor } from "@/graphql/graphql"

/** Every color people can give a folder or a tag, in the order they are offered. */
export const ITEM_COLORS: ItemColor[] = ["RED", "ORANGE", "YELLOW", "GREEN", "TEAL", "BLUE", "PURPLE", "PINK", "GRAY"]

interface Shades {
  label: string
  /** For an icon. */
  icon: string
  /** For a filled dot. */
  dot: string
  /** For a tag. */
  badge: string
  /** For the background of a tile. */
  tile: string
}

export const COLOR_SHADES: Record<ItemColor, Shades> = {
  RED: { label: "Red", icon: "text-red-500 fill-red-500/20", dot: "bg-red-500", badge: "bg-red-500/15 text-red-700 dark:text-red-300", tile: "bg-red-500/15" },
  ORANGE: { label: "Orange", icon: "text-orange-500 fill-orange-500/20", dot: "bg-orange-500", badge: "bg-orange-500/15 text-orange-700 dark:text-orange-300", tile: "bg-orange-500/15" },
  YELLOW: { label: "Yellow", icon: "text-yellow-500 fill-yellow-500/20", dot: "bg-yellow-500", badge: "bg-yellow-500/20 text-yellow-800 dark:text-yellow-300", tile: "bg-yellow-500/15" },
  GREEN: { label: "Green", icon: "text-green-500 fill-green-500/20", dot: "bg-green-500", badge: "bg-green-500/15 text-green-700 dark:text-green-300", tile: "bg-green-500/15" },
  TEAL: { label: "Teal", icon: "text-teal-500 fill-teal-500/20", dot: "bg-teal-500", badge: "bg-teal-500/15 text-teal-700 dark:text-teal-300", tile: "bg-teal-500/15" },
  BLUE: { label: "Blue", icon: "text-blue-500 fill-blue-500/20", dot: "bg-blue-500", badge: "bg-blue-500/15 text-blue-700 dark:text-blue-300", tile: "bg-blue-500/15" },
  PURPLE: { label: "Purple", icon: "text-purple-500 fill-purple-500/20", dot: "bg-purple-500", badge: "bg-purple-500/15 text-purple-700 dark:text-purple-300", tile: "bg-purple-500/15" },
  PINK: { label: "Pink", icon: "text-pink-500 fill-pink-500/20", dot: "bg-pink-500", badge: "bg-pink-500/15 text-pink-700 dark:text-pink-300", tile: "bg-pink-500/15" },
  GRAY: { label: "Gray", icon: "text-gray-500 fill-gray-500/20", dot: "bg-gray-500", badge: "bg-gray-500/15 text-gray-700 dark:text-gray-300", tile: "bg-gray-500/15" },
}

/** The color of a folder that wasn't given one. */
export const PLAIN_FOLDER: ItemColor = "BLUE"
