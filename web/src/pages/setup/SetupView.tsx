import { useState } from "react"
import { AuthLayout } from "@/layouts/AuthLayout"
import { Button } from "@/components/ui/button"
import {
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
} from "@/components/ui/card"
import {
  Field,
  FieldDescription,
  FieldError,
  FieldGroup,
  FieldLabel,
} from "@/components/ui/field"
import { Input } from "@/components/ui/input"
import { Spinner } from "@/components/ui/spinner"

// Loads the app again, which now finds a server that is set up.
const goToSignIn = () => window.location.assign("/login")

/**
 * Onboarding of a new server: names the organization and creates its first
 * administrator. The app shows this instead of any page until it is done.
 */
export default function SetupView() {
  const [organization, setOrganization] = useState("")
  const [email, setEmail] = useState("")
  const [password, setPassword] = useState("")
  const [repeated, setRepeated] = useState("")
  const [error, setError] = useState("")
  const [saving, setSaving] = useState(false)
  const [alreadyDone, setAlreadyDone] = useState(false)

  const differs = repeated !== "" && repeated !== password

  const submit = async (e: React.FormEvent) => {
    e.preventDefault()
    if (password !== repeated) return
    setError("")
    setSaving(true)
    try {
      const res = await fetch("/api/setup", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ organization_name: organization, email, password }),
      })
      if (res.ok) {
        goToSignIn()
        return
      }
      if (res.status === 409) {
        setAlreadyDone(true)
        return
      }
      const body = await res.json().catch(() => null)
      const message: string = (res.status === 400 && body?.message) || "Something went wrong. Please try again."
      setError(message.charAt(0).toUpperCase() + message.slice(1))
    } catch {
      setError("The server can't be reached. Please try again.")
    }
    setSaving(false)
  }

  if (alreadyDone) {
    return (
      <AuthLayout terms={false}>
        <Card>
          <CardHeader className="text-center">
            <CardTitle className="text-xl">This server is already set up</CardTitle>
            <CardDescription>
              Somebody else finished the setup first. Ask them for an account.
            </CardDescription>
          </CardHeader>
          <CardContent>
            <Button className="w-full" onClick={goToSignIn}>Go to sign in</Button>
          </CardContent>
        </Card>
      </AuthLayout>
    )
  }

  return (
    <AuthLayout terms={false}>
      <Card>
        <CardHeader className="text-center">
          <CardTitle className="text-xl">Set up Platrium</CardTitle>
          <CardDescription>
            Name your organization and create its first administrator.
          </CardDescription>
        </CardHeader>
        <CardContent>
          <form onSubmit={submit}>
            <FieldGroup>
              {error && <FieldError>{error}</FieldError>}
              <Field>
                <FieldLabel htmlFor="organization">Organization name</FieldLabel>
                <Input
                  id="organization"
                  autoComplete="organization"
                  maxLength={100}
                  required
                  autoFocus
                  value={organization}
                  onChange={(e) => setOrganization(e.target.value)}
                />
              </Field>
              <Field>
                <FieldLabel htmlFor="email">Your email</FieldLabel>
                <Input
                  id="email"
                  type="email"
                  autoComplete="username"
                  placeholder="name@example.com"
                  required
                  value={email}
                  onChange={(e) => setEmail(e.target.value)}
                />
                <FieldDescription>You sign in with this address.</FieldDescription>
              </Field>
              <Field>
                <FieldLabel htmlFor="password">Password</FieldLabel>
                <Input
                  id="password"
                  type="password"
                  autoComplete="new-password"
                  minLength={8}
                  required
                  value={password}
                  onChange={(e) => setPassword(e.target.value)}
                />
                <FieldDescription>At least 8 characters.</FieldDescription>
              </Field>
              <Field data-invalid={differs}>
                <FieldLabel htmlFor="repeated">Repeat password</FieldLabel>
                <Input
                  id="repeated"
                  type="password"
                  autoComplete="new-password"
                  required
                  aria-invalid={differs}
                  value={repeated}
                  onChange={(e) => setRepeated(e.target.value)}
                />
                {differs && <FieldError>The passwords are not the same.</FieldError>}
              </Field>
              <Button type="submit" disabled={saving || differs}>
                {saving && <Spinner />}
                Create administrator
              </Button>
            </FieldGroup>
          </form>
        </CardContent>
      </Card>
    </AuthLayout>
  )
}
