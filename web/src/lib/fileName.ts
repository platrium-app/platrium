/**
 * Splits a file's name into what people call it and its extension, with the dot: "Trees" and
 * ".jpeg". Names without one, such as ".env", "Notes from Dr. Lee" or "v1.2", have "" there.
 */
export function splitFileName(name: string): [stem: string, extension: string] {
  const found = /^(.+)(\.(?=\d*[a-z])[a-z\d]{1,10})$/is.exec(name)
  return found ? [found[1], found[2]] : [name, ""]
}
