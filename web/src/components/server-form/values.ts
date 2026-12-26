import type { StorageBackendTypesQuery } from "@/graphql/graphql"

/** What the server asks an administrator for. It describes the fields itself. */
export type FieldNode =
  StorageBackendTypesQuery["storageBackendTypes"][number]["fields"][number]

/** What somebody typed into fields, by the name of the field. */
export type Values = Record<string, string>

/** What the fields start with: what is there already, or else the first choice. */
export const startValues = (
  fields: FieldNode[],
  have: { name: string; value: string }[] = []
): Values =>
  Object.fromEntries(
    fields.map((f) => [
      f.name,
      have.find((v) => v.name === f.name)?.value ?? f.choices[0]?.value ?? "",
    ])
  )

/** Whether a field is asked for, which can depend on another one. */
export const isAsked = ({ onlyIf }: FieldNode, values: Values) =>
  !onlyIf || values[onlyIf.name] === onlyIf.value

/** What to send: the values of the fields that were asked for. */
export const toInput = (fields: FieldNode[], values: Values) =>
  fields
    .filter((f) => isAsked(f, values))
    .map(({ name }) => ({ name, value: values[name] ?? "" }))
