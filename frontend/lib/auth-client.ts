import { createAuthClient } from "better-auth/react";
import { jwtClient } from "better-auth/client/plugins";

export const authClient = createAuthClient({
  baseURL: process.env.NEXT_PUBLIC_APP_URL || undefined,
  plugins: [jwtClient()],
});

export const { signIn, signUp, signOut, useSession } = authClient;

/**
 * Fetches a fresh EdDSA JWT from Better Auth for authenticating requests
 * directly against the Go backend REST API and SSE streams.
 */
export async function getAuthToken(): Promise<string | null> {
  const { data, error } = await authClient.token();
  if (error || !data?.token) {
    return null;
  }
  return data.token;
}
