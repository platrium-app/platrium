import { useRef, useState, type ReactNode } from "react"
import { useMutation } from "@apollo/client/react"
import { ChevronDown, CircleCheck, FileUp } from "lucide-react"
import { CopyField } from "@/components/custom/CopyField"
import { Button } from "@/components/ui/button"
import {
  Collapsible,
  CollapsibleContent,
  CollapsibleTrigger,
} from "@/components/ui/collapsible"
import { Input } from "@/components/ui/input"
import { Label } from "@/components/ui/label"
import { Spinner } from "@/components/ui/spinner"
import { Tabs, TabsList, TabsPanel, TabsTab } from "@/components/ui/tabs"
import { Textarea } from "@/components/ui/textarea"
import { errorMessage } from "@/lib/errors"
import { formatDate } from "@/lib/format"
import type { ConnectionFieldsProps } from "@/pages/admin/idp/connections/types"
import { LicenseBanner } from "../license/LicenseBanner"
import { enteredMetadata, type SamlMetadata, type SamlState } from "./saml"
import { CHECK_SAML_METADATA } from "./samlQueries"

const ATTRIBUTES = [
  ["subject", "People are known by", "NameID"],
  ["email", "Email", "email"],
  ["name", "Name", "displayName"],
] as const

/** What the provider has to know about Platrium, then what Platrium has to know about it. */
export function SamlFields({
  state,
  onChange,
  editing,
  disabled,
}: ConnectionFieldsProps<SamlState>) {
  const [checkMetadata, { data, loading, error, reset }] =
    useMutation(CHECK_SAML_METADATA)
  const [advanced, setAdvanced] = useState(false)
  const file = useRef<HTMLInputElement>(null)

  const set = (patch: Partial<SamlState>) => onChange({ ...state, ...patch })
  const enter = (patch: Partial<SamlState>) => {
    reset()
    set(patch)
  }
  const check = (next: SamlState) => {
    const metadata = enteredMetadata(next)
    if (metadata) checkMetadata({ variables: { metadata } }).catch(() => {})
  }
  const changed = enteredMetadata(state)
  const found =
    data?.checkSamlMetadata ?? (changed ? null : state.saved?.metadata)

  const checkButton = (
    <Button
      type="button"
      variant="outline"
      disabled={disabled || loading || !changed}
      onClick={() => check(state)}
    >
      {loading && <Spinner />}
      Check
    </Button>
  )

  return (
    <div className="flex flex-col gap-6">
      <LicenseBanner />
      <Section
        title="In your provider"
        description={
          editing
            ? "The SAML app for Platrium has these addresses."
            : "Create a SAML app for Platrium with these addresses."
        }
      >
        <CopyField
          label="Sign-on URL (ACS)"
          text={state.serviceProvider.acsUrl}
        />
        <CopyField
          label="Entity ID (audience)"
          text={state.serviceProvider.entityId}
        />
      </Section>

      <Section
        title="Provider metadata"
        description={
          editing
            ? "How Platrium knows your provider."
            : "Your provider shows it once the app exists."
        }
      >
        <Tabs
          value={state.source}
          onValueChange={(v) => enter({ source: v as SamlState["source"] })}
        >
          <TabsList>
            <TabsTab value="url">From a URL</TabsTab>
            <TabsTab value="xml">From a file</TabsTab>
          </TabsList>
          <TabsPanel value="url" className="flex flex-col gap-2">
            <div className="flex gap-2">
              <Input
                aria-label="Metadata URL"
                type="url"
                value={state.url}
                onChange={(e) => enter({ url: e.target.value })}
                placeholder="https://idp.example.com/saml/metadata"
                autoComplete="off"
                spellCheck={false}
                required
                disabled={disabled}
              />
              {checkButton}
            </div>
            <p className="text-xs text-muted-foreground">
              Best, because new certificates arrive by themselves.
            </p>
          </TabsPanel>
          <TabsPanel value="xml" className="flex flex-col gap-2">
            <Textarea
              aria-label="Metadata XML"
              value={state.xml}
              onChange={(e) => enter({ xml: e.target.value })}
              placeholder={
                editing
                  ? "Unchanged. Paste new XML to replace it."
                  : "Paste the XML here"
              }
              spellCheck={false}
              required={!editing}
              disabled={disabled}
              className="field-sizing-fixed h-28 font-mono text-xs md:text-xs"
            />
            <div className="flex justify-between gap-2">
              <input
                ref={file}
                type="file"
                accept=".xml,text/xml,application/xml"
                hidden
                onChange={async (e) => {
                  const chosen = e.target.files?.[0]
                  e.target.value = ""
                  if (!chosen) return
                  const next = { ...state, xml: await chosen.text() }
                  enter(next)
                  check(next)
                }}
              />
              <Button
                type="button"
                variant="outline"
                onClick={() => file.current?.click()}
                disabled={disabled}
              >
                <FileUp />
                Choose file
              </Button>
              {checkButton}
            </div>
          </TabsPanel>
        </Tabs>
        {error && (
          <p className="text-sm font-medium text-destructive">
            {errorMessage(error)}
          </p>
        )}
        {state.saved && !state.saved.metadata && !changed && (
          <p className="text-sm font-medium text-destructive">
            The metadata can't be used any more, so nobody can sign in. Add it
            again.
          </p>
        )}
        {found && <Found metadata={found} />}
      </Section>

      <Collapsible open={advanced} onOpenChange={setAdvanced}>
        <CollapsibleTrigger
          render={
            <Button
              type="button"
              variant="ghost"
              size="sm"
              className="-ml-2 text-muted-foreground"
            />
          }
        >
          <ChevronDown
            className={`size-4 transition-transform ${advanced ? "" : "-rotate-90"}`}
          />
          Attributes
        </CollapsibleTrigger>
        <CollapsibleContent className="flex flex-col gap-3 pt-3">
          <div className="grid gap-4 sm:grid-cols-3">
            {ATTRIBUTES.map(([key, label, placeholder]) => (
              <div key={key} className="flex flex-col gap-2">
                <Label htmlFor={`saml-${key}`}>{label}</Label>
                <Input
                  id={`saml-${key}`}
                  value={state.attributes[key]}
                  onChange={(e) =>
                    set({
                      attributes: {
                        ...state.attributes,
                        [key]: e.target.value,
                      },
                    })
                  }
                  placeholder={placeholder}
                  spellCheck={false}
                  disabled={disabled}
                />
              </div>
            ))}
          </div>
          <p className="text-xs text-muted-foreground">
            {editing
              ? "If you change what people are known by, those who signed in before get new accounts."
              : "Leave these empty unless your provider uses other names."}
          </p>
        </CollapsibleContent>
      </Collapsible>
    </div>
  )
}

function Section({
  title,
  description,
  children,
}: {
  title: string
  description: string
  children: ReactNode
}) {
  return (
    <section className="flex flex-col gap-3">
      <div className="flex flex-col gap-0.5">
        <h3 className="text-sm font-medium">{title}</h3>
        <p className="text-sm text-muted-foreground">{description}</p>
      </div>
      {children}
    </section>
  )
}

/** The provider that the metadata is of. */
function Found({ metadata }: { metadata: SamlMetadata }) {
  return (
    <div className="flex items-start gap-3 rounded-lg border px-3 py-2.5">
      <CircleCheck className="mt-0.5 size-4 shrink-0 text-emerald-600 dark:text-emerald-400" />
      <div className="flex min-w-0 flex-col gap-0.5">
        <span className="text-sm font-medium break-all">
          {metadata.entityId}
        </span>
        <span className="text-xs break-all text-muted-foreground">
          Signs in at {new URL(metadata.signInUrl).host}
        </span>
        <span className="text-xs text-muted-foreground">
          Valid until {formatDate(metadata.expiresAt)}
        </span>
      </div>
    </div>
  )
}
