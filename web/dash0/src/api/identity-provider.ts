/**
 * The verified domains and the identity provider of an organization, and the
 * identity provider of the server (spec 2026-12-31-01). Both are the same API
 * under two addresses. Owners only, super admins for the server.
 */
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";

import { apiFetch, ApiError } from "./client";

/** Whose identity provider a component edits. */
export type IdentityProviderScope = { org: string; server?: boolean };

export interface OrgDomain {
  uid: string;
  domain: string;
  status: "pending" | "verified" | "failing";
  /** The record that proves the domain. host is the name relative to the zone. */
  record: { type: string; name: string; host: string; value: string };
  verifiedAt?: string;
  lastCheckedAt?: string;
  lastCheckResult?: "found" | "missing" | "mismatch" | "error";
  /** When a failing domain stops being verified. */
  lostAt?: string;
  /** What the last check found instead of the expected value. */
  foundValues?: string[];
  /** Since when its accounts can only sign in with the connection. */
  managedAt?: string;
}

/** Who managing the accounts of a domain concerns. */
export interface OrgDomainAccounts {
  data: {
    userUid: string;
    email: string;
    name?: string;
    role: string;
    /** Last sign-in with the connection, absent when they never did. */
    signedInAt?: string;
  }[];
  /** Accounts of the domain that are not members. */
  others: number;
  ownersWithSsoFallback: number;
}

export interface IdentityProviderSettings {
  preset: string;
  issuer: string;
  clientId: string;
  scopes?: string;
  emailClaim?: string;
  nameClaim?: string;
  /** A date, 2028-01-31. */
  secretExpiresOn?: string;
  // The server only.
  avatarClaim?: string;
  groupsClaim?: string;
  superAdminGroups?: string;
  orgAdminGroups?: string;
}

export type JoinRole = "user" | "viewer";
export type JoinMode = "auto" | "approval";

export interface IdentityProviderConnection {
  uid: string;
  name: string;
  active: boolean;
  /** The settings in use, absent before the first activation. */
  settings?: IdentityProviderSettings;
  draft?: { settings: IdentityProviderSettings; newSecret: boolean; testedAt?: string };
  joinRole?: JoinRole;
  joinMode?: JoinMode;
  /** The provider asks for a second factor itself. */
  providerTwoFactor?: boolean;
  redirectUri: string;
  loginUri?: string;
  /** What the environment of the server decides: name, issuer, clientSecret... */
  environment?: string[];
  linkedAccounts: number;
}

export interface TestSignIn {
  uid: string;
  status: "pending" | "passed" | "failed";
  draft: boolean;
  /** Why this person would be refused. The settings can be right all the same. */
  reason?: string;
  detail?: string;
  email?: string;
  name?: string;
  account?: "create" | "link" | "confirm" | "open";
  cleaned?: boolean;
  membership?: "member" | "joins" | "request";
  role?: string;
  roles?: string[];
  claims?: Record<string, unknown>;
}

export interface RefusedSignIn {
  uid: string;
  reference: string;
  reason: string;
  email?: string;
  detail?: string;
  createdAt: string;
}

const base = ({ org, server }: IdentityProviderScope) =>
  server ? "/api/v1/system/identity-provider" : `/api/v1/orgs/${org}/identity-provider`;

const scopeKey = ({ org, server }: IdentityProviderScope) => (server ? "server" : org);

const domainsKey = (org: string) => ["org-domains", org];
const connectionKey = (scope: IdentityProviderScope) => ["identity-provider", scopeKey(scope)];

export function useOrgDomains(org: string, enabled = true) {
  return useQuery({
    queryKey: domainsKey(org),
    queryFn: () => apiFetch<{ data: OrgDomain[] }>(`/api/v1/orgs/${org}/domains`),
    select: (response) => response.data,
    enabled: !!org && enabled,
  });
}

export function useOrgDomainMutations(org: string) {
  const queryClient = useQueryClient();
  // On the hosted service, a verified domain opens the provisioning (SCIM).
  const refreshScim = () => void queryClient.invalidateQueries({ queryKey: ["scim", org] });
  const onSuccess = () => {
    refreshScim();

    return queryClient.invalidateQueries({ queryKey: domainsKey(org) });
  };
  const url = `/api/v1/orgs/${org}/domains`;

  return {
    add: useMutation({
      mutationFn: (domain: string) =>
        apiFetch<OrgDomain>(url, { method: "POST", body: JSON.stringify({ domain }) }),
      onSuccess,
    }),
    // The answer alone carries the values found, so it goes in the cache.
    check: useMutation({
      mutationFn: (uid: string) => apiFetch<OrgDomain>(`${url}/${uid}/check`, { method: "POST" }),
      onSuccess: (checked) => {
        queryClient.setQueryData<{ data: OrgDomain[] }>(domainsKey(org), (list) =>
          list && { data: list.data.map((domain) => (domain.uid === checked.uid ? checked : domain)) },
        );
        refreshScim();
      },
    }),
    remove: useMutation({
      mutationFn: (uid: string) => apiFetch<void>(`${url}/${uid}`, { method: "DELETE" }),
      onSuccess,
    }),
    manage: useMutation({
      mutationFn: ({ uid, managed }: { uid: string; managed: boolean }) =>
        apiFetch<OrgDomain>(`${url}/${uid}`, { method: "PATCH", body: JSON.stringify({ managed }) }),
      onSuccess,
    }),
  };
}

/** Read just before the domain is managed, so never from the cache. */
export function useOrgDomainAccounts(org: string, uid: string | undefined) {
  return useQuery({
    queryKey: ["org-domain-accounts", org, uid],
    queryFn: () => apiFetch<OrgDomainAccounts>(`/api/v1/orgs/${org}/domains/${uid}/accounts`),
    enabled: !!uid,
    staleTime: 0,
    gcTime: 0,
  });
}

/** The connection, or null when nothing is set up. */
export function useIdentityProvider(scope: IdentityProviderScope, enabled = true) {
  return useQuery({
    queryKey: connectionKey(scope),
    queryFn: async () => {
      try {
        return await apiFetch<IdentityProviderConnection>(base(scope));
      } catch (err) {
        if (err instanceof ApiError && err.status === 404) return null;
        throw err;
      }
    },
    enabled: !!scope.org && enabled,
  });
}

export interface ConnectionUpdate {
  name?: string;
  secretExpiresOn?: string;
  joinRole?: JoinRole;
  joinMode?: JoinMode;
  providerTwoFactor?: boolean;
}

export function useIdentityProviderMutations(scope: IdentityProviderScope) {
  const queryClient = useQueryClient();
  const url = base(scope);
  // Every write answers the connection as it is now.
  const onSuccess = (connection: IdentityProviderConnection) => {
    queryClient.setQueryData(connectionKey(scope), connection);
    void queryClient.invalidateQueries({ queryKey: ["providers"] });
  };
  const send = (path: string, method: string, body?: unknown) =>
    apiFetch<IdentityProviderConnection>(`${url}${path}`, {
      method,
      body: body === undefined ? undefined : JSON.stringify(body),
    });

  return {
    create: useMutation({ mutationFn: (name: string) => send("", "POST", { name }), onSuccess }),
    update: useMutation({ mutationFn: (data: ConnectionUpdate) => send("", "PATCH", data), onSuccess }),
    saveDraft: useMutation({
      mutationFn: (data: { settings: IdentityProviderSettings; clientSecret?: string }) =>
        send("/draft", "PUT", data),
      onSuccess,
    }),
    dropDraft: useMutation({ mutationFn: () => send("/draft", "DELETE"), onSuccess }),
    activate: useMutation({
      mutationFn: () => send("/activate", "POST"),
      onSuccess: (connection) => {
        onSuccess(connection);
        // The organization can now require it.
        void queryClient.invalidateQueries({ queryKey: ["org-settings"] });
      },
    }),
    remove: useMutation({
      mutationFn: () => apiFetch<void>(url, { method: "DELETE" }),
      onSuccess: () => {
        queryClient.setQueryData(connectionKey(scope), null);
        void queryClient.invalidateQueries({ queryKey: ["providers"] });
        void queryClient.invalidateQueries({ queryKey: ["org-settings"] });
      },
    }),
    // The settings of the server are shown inside an organization, where the
    // test comes back.
    startTest: useMutation({
      mutationFn: () =>
        apiFetch<{ uid: string; url: string }>(
          `${url}/test${scope.server ? `?org=${encodeURIComponent(scope.org)}` : ""}`,
          { method: "POST" },
        ),
    }),
  };
}

export function useTestSignIn(scope: IdentityProviderScope, uid: string | undefined) {
  return useQuery({
    queryKey: [...connectionKey(scope), "test", uid],
    queryFn: () => apiFetch<TestSignIn>(`${base(scope)}/test/${uid}`),
    enabled: !!uid,
    // Kept for an hour by the server: an old address answers 404.
    retry: false,
  });
}

export function useRefusedSignIns(scope: IdentityProviderScope, enabled = true) {
  return useQuery({
    queryKey: [...connectionKey(scope), "refusals"],
    queryFn: () => apiFetch<{ data: RefusedSignIn[] }>(`${base(scope)}/refusals`),
    select: (response) => response.data,
    enabled,
  });
}

export function useResolveRefusal(scope: IdentityProviderScope) {
  const queryClient = useQueryClient();

  return useMutation({
    mutationFn: ({ uid, decision }: { uid: string; decision: "same_person" | "new_person" }) =>
      apiFetch<void>(`${base(scope)}/refusals/${uid}/resolve`, {
        method: "POST",
        body: JSON.stringify({ decision }),
      }),
    onSuccess: () =>
      queryClient.invalidateQueries({ queryKey: [...connectionKey(scope), "refusals"] }),
  });
}
