import { createServer, type Server } from "node:http";
import type { AddressInfo } from "node:net";
import { createSign, generateKeyPairSync, randomBytes } from "node:crypto";

/** Who the fake identity provider signs in. */
export interface FakeIdentity {
  sub: string;
  email: string;
  name?: string;
}

export interface FakeOIDCProvider {
  issuer: string;
  close: () => Promise<void>;
}

interface FakeOIDCOptions {
  /** 0 takes a free port. */
  port?: number;
  clientId: string;
  identity: () => FakeIdentity;
  /** The person cancels, or the provider says no. */
  refuses?: () => boolean;
}

function base64url(input: Buffer | string): string {
  return Buffer.from(input).toString("base64url");
}

/**
 * Just enough of an OpenID provider for a browser test: discovery, an
 * authorize endpoint that answers at once (a code, or `access_denied` when
 * `refuses()`), a token endpoint returning an RS256 ID token for `identity()`
 * with the nonce of the request, and the JWKS to verify it.
 */
export async function startFakeOIDCProvider(options: FakeOIDCOptions): Promise<FakeOIDCProvider> {
  const { privateKey, publicKey } = generateKeyPairSync("rsa", { modulusLength: 2048 });
  const jwk = { ...publicKey.export({ format: "jwk" }), kid: "e2e-key", alg: "RS256", use: "sig" };
  const nonces = new Map<string, string>();
  let issuer = "";

  const idToken = (nonce: string | undefined): string => {
    const now = Math.floor(Date.now() / 1000);
    const { sub, email, name } = options.identity();
    const header = base64url(JSON.stringify({ alg: "RS256", typ: "JWT", kid: "e2e-key" }));
    const payload = base64url(
      JSON.stringify({
        iss: issuer,
        aud: options.clientId,
        sub,
        email,
        email_verified: true,
        name: name ?? "Test User",
        ...(nonce && { nonce }),
        iat: now,
        exp: now + 300,
      }),
    );
    const signature = createSign("RSA-SHA256").update(`${header}.${payload}`).sign(privateKey);
    return `${header}.${payload}.${base64url(signature)}`;
  };

  const server: Server = createServer((req, res) => {
    const url = new URL(req.url ?? "/", issuer);
    const json = (body: unknown) => {
      res.writeHead(200, { "Content-Type": "application/json" });
      res.end(JSON.stringify(body));
    };

    switch (url.pathname) {
      case "/.well-known/openid-configuration":
        return json({
          issuer,
          authorization_endpoint: `${issuer}/authorize`,
          token_endpoint: `${issuer}/token`,
          jwks_uri: `${issuer}/jwks`,
          response_types_supported: ["code"],
          subject_types_supported: ["public"],
          id_token_signing_alg_values_supported: ["RS256"],
        });
      case "/jwks":
        return json({ keys: [jwk] });
      case "/authorize": {
        const back = new URL(url.searchParams.get("redirect_uri") ?? "");
        if (options.refuses?.()) {
          back.searchParams.set("error", "access_denied");
        } else {
          const code = randomBytes(8).toString("hex");
          nonces.set(code, url.searchParams.get("nonce") ?? "");
          back.searchParams.set("code", code);
        }
        back.searchParams.set("state", url.searchParams.get("state") ?? "");
        res.writeHead(302, { Location: back.toString() });
        return res.end();
      }
      case "/token": {
        let form = "";
        req.on("data", (chunk: Buffer) => {
          form += chunk.toString();
        });
        req.on("end", () =>
          json({
            access_token: "e2e-provider-access-token",
            token_type: "Bearer",
            expires_in: 3600,
            id_token: idToken(nonces.get(new URLSearchParams(form).get("code") ?? "")),
          }),
        );
        return;
      }
      default:
        res.writeHead(404);
        res.end();
    }
  });

  await new Promise<void>((resolve, reject) => {
    server.once("error", reject);
    server.listen(options.port ?? 0, "127.0.0.1", resolve);
  });
  issuer = `http://127.0.0.1:${(server.address() as AddressInfo).port}`;

  return {
    issuer,
    close: () => new Promise((resolve) => server.close(() => resolve())),
  };
}
