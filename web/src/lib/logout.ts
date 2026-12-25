/** Ends the session, and goes to the sign-in page even if the server can't be reached. */
export async function logout() {
  try {
    await fetch("/api/auth/logout", { method: "POST" })
  } finally {
    window.location.href = "/login"
  }
}
