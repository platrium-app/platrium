import { useParams } from "react-router-dom"
import edition from "@edition"
import { SingleTenantLogin } from "@/components/auth/SingleTenantLogin"

export default function LoginView() {
  const { alias } = useParams<{ alias?: string }>()
  return edition.Login ? <edition.Login alias={alias} /> : <SingleTenantLogin />
}
