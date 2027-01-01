/**
 * Whether an organization's auto-join pattern admits an address.
 *
 * The server matches the pattern up to the end of the address, so that
 * `@acme\.com` does not admit `eve@acme.com.evilco.example`. The preview applies
 * the same rule: keep it in sync with compileAutoJoinPattern in
 * server/internal/handlers/auth/autojoin_regex.go.
 *
 * A pattern that does not compile admits nobody. It is compiled on its own
 * first: an unbalanced parenthesis could otherwise close the added group.
 */
export function autoJoinPatternMatches(
  pattern: string,
  email: string,
): boolean {
  try {
    new RegExp(pattern);

    return new RegExp(`(?:${pattern})$`).test(email);
  } catch {
    return false;
  }
}
