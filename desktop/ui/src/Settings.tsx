import { useEffect, useState, type ReactNode } from "react"
import { ChevronRight, ExternalLink, Settings as SettingsIcon } from "lucide-react"
import { Link } from "react-router-dom"
import { ACCOUNT_NAV_ITEMS, Label, RadioGroup, RadioGroupItem, useSetBreadcrumbs } from "web"
import { about, openWeb, type About, type Account } from "./native"
import { setWay, useWay, WAYS, type Way } from "./openWith"
import { Picture } from "./Picture"
import { useProfile } from "./useProfile"

const ROW = "flex w-full items-center gap-3 px-4 py-3 text-left text-sm"

function Section({ title, text, children }: { title: string; text?: string; children: ReactNode }) {
  return (
    <section className="flex flex-col gap-2">
      <h2 className="px-1 text-sm font-medium">{title}</h2>
      <div className="divide-y overflow-hidden rounded-2xl border bg-card">{children}</div>
      {text && <p className="px-1 text-xs text-muted-foreground">{text}</p>}
    </section>
  )
}

function Row({ label, children }: { label: string; children?: string }) {
  return (
    <div className={ROW}>
      <span className="flex-1">{label}</span>
      <span className="min-w-0 truncate text-muted-foreground select-text">{children}</span>
    </div>
  )
}

/** The settings of the app on this computer, and what is known about the account. */
export function Settings({ account }: { account: Account }) {
  useSetBreadcrumbs([{ label: "Settings", icon: SettingsIcon }])
  const { name, organization } = useProfile(account)
  const way = useWay()
  const [app, setApp] = useState<About>()
  useEffect(() => void about().then(setApp), [])

  return (
    <div className="min-h-0 flex-1 overflow-y-auto">
      <div className="mx-auto flex w-full max-w-xl flex-col gap-8 p-2 pb-8">
        <div className="flex flex-col items-center gap-3 pt-4 text-center">
          <Picture name={name} className="size-20 text-2xl" />
          <div>
            <h1 className="text-xl font-semibold tracking-tight">{name}</h1>
            <p className="text-sm text-muted-foreground select-text">{account.email}</p>
          </div>
        </div>

        <Section title="Account">
          <Row label="Organization">{organization}</Row>
          <Row label="Server">{new URL(account.server).host}</Row>
          {ACCOUNT_NAV_ITEMS.map((item) => (
            <Link key={item.id} to={item.path} className={`${ROW} hover:bg-accent/40`}>
              <span className="flex-1">{item.label}</span>
              <ChevronRight className="size-4 text-muted-foreground" />
            </Link>
          ))}
          <button type="button" className={`${ROW} hover:bg-accent/40`} onClick={() => void openWeb(account.key, "/")}>
            <span className="flex-1">Open in browser</span>
            <ExternalLink className="size-4 text-muted-foreground" />
          </button>
        </Section>

        <Section title="When you open a file" text="Files that Platrium WorkSpace can open always open there.">
          <RadioGroup value={way} onValueChange={(value) => setWay(value as Way)} className="gap-0 divide-y">
            {WAYS.map(({ value, label, text }) => (
              <Label key={value} className={`${ROW} cursor-pointer font-normal`}>
                <RadioGroupItem value={value} />
                <span className="flex flex-col gap-0.5">
                  {label}
                  <span className="text-xs text-muted-foreground">{text}</span>
                </span>
              </Label>
            ))}
          </RadioGroup>
        </Section>

        <Section title="About">
          <Row label="Version">{app?.version}</Row>
          <Row label="System">{app?.system}</Row>
        </Section>
      </div>
    </div>
  )
}
