import { useState } from "react"
import { useLocation, useNavigate } from "react-router-dom"
import { useQuery } from "@apollo/client/react"
import { AuthMessage } from "@/components/auth/AuthMessage"
import { LoginForm, SingleTenantLogin } from "@/components/auth/SingleTenantLogin"
import { Button } from "@/components/ui/button"
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card"
import { Field, FieldGroup, FieldLabel } from "@/components/ui/field"
import { Input } from "@/components/ui/input"
import { Spinner } from "@/components/ui/spinner"
import { graphql } from "@/graphql"
import { AuthLayout } from "@/layouts/AuthLayout"
import { errorCode } from "@/lib/errors"
import { ssoErrorMessage } from "@/lib/ssoErrors"

const GET_IS_MULTI_TENANT = graphql(`
  query GetIsMultiTenant {
    serverInfo {
      isMultiTenant
    }
  }
`)

const GET_TENANT_AUTH_CONFIG = graphql(`
  query GetTenantAuthConfig($alias: String!) {
    tenantAuthConfigByAlias(alias: $alias) {
      tenantId
      name
      alias
      defaultIdpId
      providers {
        id
        name
        type
      }
    }
  }
`)

/** Signing in on a server that may have several organizations. */
export function TenantLogin({ alias }: { alias?: string }) {
  const { data, loading } = useQuery(GET_IS_MULTI_TENANT, { skip: !!alias })

  if (alias) return <AliasLogin key={alias} alias={alias} />
  if (loading) return <AuthMessage title={<Spinner />} />
  return data?.serverInfo.isMultiTenant ? <AliasForm /> : <SingleTenantLogin />
}

/** Asks which organization to sign in to. */
function AliasForm() {
  const [alias, setAlias] = useState("")
  const navigate = useNavigate()
  const location = useLocation()
  const error = ssoErrorMessage(new URLSearchParams(location.search).get("error"))

  const handleSubmit = (e: React.FormEvent) => {
    e.preventDefault()
    // The state says where to go after signing in.
    if (alias.trim()) navigate(`/login/${encodeURIComponent(alias.trim())}`, { state: location.state })
  }

  return (
    <AuthLayout>
      <Card>
        <CardHeader className="text-center">
          <CardTitle className="text-xl">Welcome back</CardTitle>
          <CardDescription>Enter your organization's alias to continue</CardDescription>
        </CardHeader>
        <CardContent>
          {error && (
            <div className="mb-4 rounded-md bg-destructive/15 p-3 text-sm text-destructive">{error}</div>
          )}
          <form onSubmit={handleSubmit}>
            <FieldGroup>
              <Field>
                <FieldLabel htmlFor="alias">Organization alias</FieldLabel>
                <Input
                  id="alias"
                  placeholder="acme"
                  autoCapitalize="none"
                  autoCorrect="off"
                  spellCheck={false}
                  required
                  autoFocus
                  value={alias}
                  onChange={(e) => setAlias(e.target.value)}
                />
              </Field>
              <Field>
                <Button type="submit">Continue</Button>
              </Field>
            </FieldGroup>
          </form>
        </CardContent>
      </Card>
    </AuthLayout>
  )
}

/** Signs in to one organization. */
function AliasLogin({ alias }: { alias: string }) {
  const { data, loading, error } = useQuery(GET_TENANT_AUTH_CONFIG, { variables: { alias } })
  const navigate = useNavigate()
  const location = useLocation()

  if (loading) return <AuthMessage title={<Spinner />} />
  if (!data) {
    const unknown = errorCode(error) === "NOT_FOUND"
    return (
      <AuthMessage
        title={unknown ? "Organization not found" : "Couldn't load the sign-in page"}
        description={unknown ? `There is no organization with the alias "${alias}" here.` : error?.message}
      >
        <Button className="w-full" onClick={() => navigate("/login", { state: location.state })}>
          Try another alias
        </Button>
      </AuthMessage>
    )
  }
  return <LoginForm config={data.tenantAuthConfigByAlias} />
}
