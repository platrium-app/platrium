import { useState } from "react"
import { useMutation, useQuery } from "@apollo/client/react"
import { BadgeCheck, CircleAlertIcon, ShieldCheck } from "lucide-react"
import { PlaceholderView } from "@/components/custom/PlaceholderView"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import { Spinner } from "@/components/ui/spinner"
import { useSetBreadcrumbs } from "@/contexts/BreadcrumbContext"
import type { LicenseState } from "@/graphql/graphql"
import { errorMessage } from "@/lib/errors"
import { formatDate } from "@/lib/format"
import { Row } from "../Facts"
import { InstallDialog } from "./InstallDialog"
import { LicenseBanner } from "./LicenseBanner"
import { CREATE_LICENSE_REQUEST, LICENSE, type License } from "./licenseQueries"

const STATES: Record<
  LicenseState,
  { label: string; variant: "success" | "warning" | "destructive" | "outline" }
> = {
  NONE: { label: "None", variant: "outline" },
  ACTIVE: { label: "Active", variant: "success" },
  ENDING: { label: "Ending", variant: "warning" },
  ENDED: { label: "Ended", variant: "destructive" },
  OVER_LIMIT: { label: "Too many users", variant: "destructive" },
  INVALID: { label: "Invalid", variant: "destructive" },
}

/** The license of the whole server. */
export default function AdminLicenseView() {
  useSetBreadcrumbs([
    { label: "Admin console", icon: ShieldCheck },
    { label: "License", icon: BadgeCheck },
  ])
  const { data, error } = useQuery(LICENSE, {
    fetchPolicy: "cache-and-network",
  })
  const [createRequest, requesting] = useMutation(CREATE_LICENSE_REQUEST)
  const [request, setRequest] = useState<string | null>(null)

  if (!data) {
    return error ? (
      <PlaceholderView
        icon={CircleAlertIcon}
        variant="error"
        title="Couldn't load the license"
        description={errorMessage(error)}
      />
    ) : (
      <div className="flex flex-1 items-center justify-center">
        <Spinner className="size-6 text-muted-foreground" />
      </div>
    )
  }

  const { license } = data
  const none = license.state === "NONE"
  const install = (
    <div className="flex flex-col gap-2">
      <Button
        className="self-center"
        variant={none ? "default" : "outline"}
        disabled={requesting.loading}
        onClick={() =>
          createRequest().then(
            ({ data }) => data && setRequest(data.createLicenseRequest),
            () => {} // shown below
          )
        }
      >
        {requesting.loading && <Spinner />}
        {none ? "Install a license" : "Replace license"}
      </Button>
      {requesting.error && (
        <p className="text-sm font-medium text-destructive">
          {errorMessage(requesting.error)}
        </p>
      )}
    </div>
  )

  return (
    <div className="flex h-full w-full flex-1 flex-col overflow-auto">
      {none ? (
        <PlaceholderView
          icon={BadgeCheck}
          title="No license"
          description="Enterprise features need one. Everything else works."
          action={install}
        />
      ) : (
        <div className="flex max-w-3xl flex-col gap-4 px-1 pt-1 pb-4">
          <LicenseBanner />
          <Facts license={license} />
          <div className="flex">{install}</div>
        </div>
      )}
      {request && (
        <InstallDialog request={request} onClose={() => setRequest(null)} />
      )}
    </div>
  )
}

function Facts({ license }: { license: License }) {
  const { state, terms, users, problem } = license
  const { label, variant } = STATES[state]
  return (
    <dl className="divide-y rounded-2xl border text-sm">
      <Row label="Status">
        <Badge variant={variant}>{label}</Badge>
      </Row>
      {problem && <Row label="Problem">{problem}</Row>}
      {terms && (
        <>
          <Row label="Licensed to">{terms.customer}</Row>
          <Row label="Plan">
            <span className="capitalize">{terms.plan}</span>
            {terms.trial && " trial"}
          </Row>
        </>
      )}
      <Row label="Users">
        {users.toLocaleString()}
        {terms?.maxUsers != null && ` of ${terms.maxUsers.toLocaleString()}`}
        {terms && terms.maxUsers == null && ", no limit"}
      </Row>
      {terms && !terms.trial && (
        <Row label="Paid until">{formatDate(terms.paidUntil)}</Row>
      )}
      {terms && <Row label="Works until">{formatDate(terms.endsAt)}</Row>}
      {terms && <Row label="License ID">{terms.id}</Row>}
    </dl>
  )
}
