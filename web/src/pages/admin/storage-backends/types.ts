import type {
  StorageBackendsQuery,
  StorageBackendTypesQuery,
} from "@/graphql/graphql"

export type BackendNode = StorageBackendsQuery["storageBackends"][number]
export type StepNode = BackendNode["steps"][number]
export type BackendType = StorageBackendTypesQuery["storageBackendTypes"][number]
export type FieldNode = BackendType["fields"][number]

/** What somebody typed into fields, by the name of the field. */
export type Values = Record<string, string>

/** What to call it. One without a name goes by its ID. */
export const nameOf = (b: BackendNode) => b.name || b.id

/** Whether it still has to be set up. */
export const inSetup = (b: BackendNode) =>
  b.state === "PROVISIONING" || b.state === "PROVISIONING_FAILED"

/** The step that the setup is at. It is undefined once all are done. */
export const currentStep = (b: BackendNode) =>
  b.steps.find((s) => s.state !== "DONE")

/** Whether the setup goes on only once an administrator did something. */
export const needsSomebody = (b: BackendNode) =>
  b.state === "PROVISIONING_FAILED" ||
  (b.state === "PROVISIONING" && currentStep(b)?.state === "BY_HAND")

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

export const toInput = (values: Values) =>
  Object.entries(values).map(([name, value]) => ({ name, value }))
