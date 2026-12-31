import { useAuth } from "@/contexts/AuthContext";

/**
 * Signs out, then opens the login form of `org` (or the general one). The login
 * page sends a signed-in visitor back to their org, so a person who has to use
 * another sign-in method signs out first.
 */
export function useSignInAgain(): (org?: string, returnTo?: string) => Promise<void> {
  const { logout } = useAuth();

  return async (org, returnTo) => {
    await logout();

    const basepath = import.meta.env.VITE_BASE_URL || "";
    const page = org ? `/orgs/${encodeURIComponent(org)}/login` : "/login";
    const query = returnTo ? `?${new URLSearchParams({ returnTo }).toString()}` : "";
    window.location.href = `${basepath}${page}${query}`;
  };
}
