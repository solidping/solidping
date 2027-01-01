---
sidebar_position: 4.2
title: Single sign-on (SSO)
description: Let your team sign in to SolidPing with Okta, Microsoft Entra ID, Google Workspace, Keycloak or any OpenID Connect provider.
---

# Single sign-on (SSO)

*Since v0.81*, an organization can have its own identity provider: its members sign in to SolidPing with their company account. It works with Okta, Microsoft Entra ID, Google Workspace, Keycloak and any other OpenID Connect provider, on the hosted service and on self-hosted servers. It is free on every plan.

## Before you start

**Which setup do I need?** On the hosted service, or on a server shared by several companies, connect the provider to your **organization**: this page. On a self-hosted server used by one company, a super admin can also set one provider for the **whole server** in **Server settings → Identity provider**. The form and the test are the same, without a domain to prove. See [the server's provider](#the-provider-of-the-whole-server).

**What happens when somebody leaves?** They cannot sign in with the provider anymore as soon as you disable them there. A session that is already open ends after 7 days at most, or after the session length of your organization when you set one. Their API tokens keep working: remove them from **Organization → Members** to end both. [SCIM](./scim.md) does it for you, at once.

**What if the provider is down?** The other sign-in methods of an account keep working, unless you [require single sign-on](./authentication.md#requiring-single-sign-on). In that case, owners can still get in with a passkey, or with a password and an authenticator app. Set one of them up on an owner's account before you turn the requirement on.

**Is the provider reachable?** SolidPing calls it to read its keys and to finish each sign-in. The hosted service cannot use a provider that only answers inside your network.

## 1. Prove your domain

An **owner** opens **Organization → Identity provider**, enters the domain of the company's email addresses (`acme.com`) and selects **Add domain**. The page shows a TXT record to create at your DNS provider:

| Type | Name | Value |
|---|---|---|
| `TXT` | `_solidping-challenge.acme.com` | `solidping-domain-verification=...` |

![A domain waiting for its DNS record, with the type, the name and the value to copy](/img/features/identity-provider-domain.webp)

The value never changes, so you can send it to the person who manages your DNS and come back later. Then select **Check now**: the page says whether the record is missing, right, or holds another value.

- Leave the record in place. It is checked every day. After three days without it, the owners get an email. After fourteen days, the domain is not verified anymore and nobody signs in through it.
- Each domain is proved on its own: `eu.acme.com` is not covered by `acme.com`.
- Shared mail domains such as `gmail.com` are refused.
- A domain belongs to one organization at a time.

## 2. Connect the provider

In **Connection**, give a name to the sign-in button and select **Set up**. The page shows two addresses to copy into your provider:

- the **Redirect URI**, which every provider needs;
- the **Initiate login URI**, which lets people start from a tile in Okta or in Microsoft's My Apps. It is optional.

Then follow the section of your provider, and come back with a client ID and a client secret.

### Okta

1. In the Okta admin console, open **Applications → Applications → Create App Integration**. Choose **OIDC - OpenID Connect**, then **Web Application**.
2. Paste the redirect URI in **Sign-in redirect URIs**. Leave **Authorization Code** as the only grant type.
3. In **Assignments**, choose who may use SolidPing, and save.
4. For the tile: in the **General** tab, edit the settings, set **Login initiated by** to **Either Okta or App**, and paste the address in **Initiate login URI**.
5. Copy the **Client ID** and the **Client secret** from the **General** tab.

In SolidPing, choose **Okta** and enter the address of your Okta, such as `acme.okta.com`.

### Microsoft Entra ID

1. In the Entra admin center, open **Entra ID → App registrations → New registration**. Choose **Accounts in this organizational directory only**.
2. In **Redirect URI**, choose the **Web** platform and paste the redirect URI. Select **Register**.
3. On the **Overview** page, copy the **Application (client) ID** and the **Directory (tenant) ID**.
4. In **Certificates & secrets**, select **New client secret**, and copy its **Value** at once: it is not shown again. Note when it expires.
5. In **Token configuration**, select **Add optional claim → ID** and add **email**.
6. For the tile: in **Branding & properties**, paste the initiate login URI in **Home page URL**.
7. By default, everybody in your directory may use the application. To choose who can, open **Enterprise apps**, pick the application, set **Assignment required** to **Yes** in **Properties**, and assign people in **Users and groups**.

In SolidPing, choose **Microsoft Entra ID**, enter the tenant ID and the client ID, and the date the secret expires: the owners get an email 30, 7 and 1 days before.

### Google Workspace

1. In the [Google Cloud console](https://console.cloud.google.com/auth/overview), pick or create a project of your organization and open **Google Auth Platform**. In **Audience**, choose **Internal**.
2. In **Clients**, create a client of type **Web application** and paste the redirect URI in **Authorized redirect URIs**.
3. Copy the client ID and the client secret before you close the window: the secret is not shown again.

In SolidPing, choose **Google Workspace**. Only the accounts of a Google Workspace whose domain you have verified get in. A personal Google account that uses a work address is refused.

### Keycloak

1. In your realm, open **Clients → Create client**. Keep **OpenID Connect** and choose a client ID, such as `solidping`.
2. Turn **Client authentication** on, and keep **Standard flow**.
3. Paste the redirect URI in **Valid redirect URIs**, and save.
4. Copy the **Client Secret** from the **Credentials** tab.
5. The email address of each user must be marked **Email verified** in Keycloak. Otherwise the sign-in is refused.

In SolidPing, choose **Keycloak**, then enter the address of the server, such as `https://sso.acme.com`, and the name of the realm.

### Another provider

Choose **Other (OpenID Connect)** and enter the **issuer**: the address that serves `/.well-known/openid-configuration`. Register an application that uses the authorization code flow with a client secret. **Advanced** holds the scopes and the names of the claims, for a provider that does not use the usual ones.

## 3. Test, then use it

**Save and test** sends you to your provider, and back to the page. It shows what the provider sent and what a real sign-in would do for you: create an account, open the existing one, or refuse it and why. The test changes nothing: no account, no link, no session.

Your provider sends people back to the [base URL](/configuration) of SolidPing. Open the dashboard at that address to run the test.

![A test sign-in that succeeded, before the connection is put in use](/img/features/identity-provider-test.webp)

When it succeeds, select **Put in use**. Later changes work the same way: people keep signing in with the current settings until the new ones pass a test and you put them in use. A wrong secret can never lock your team out.

## How people sign in

- On the sign-in page of your organization, a button carries the name of the connection.
- On any sign-in page, **Single sign-on (SSO)** asks for the work email address and finds the provider from its domain.
- From the tile in Okta or My Apps, when you gave the initiate login URI.

The first sign-in of an address on a verified domain creates the account and makes the person a member. In **New members**, choose their role (**viewer** or **user**) and whether they join at once or wait for an admin. When the organization has no seat left, an admin decides too.

An account that already exists with this address is linked at the first sign-in. If its address was never confirmed, its password, sessions and API tokens are removed first: somebody else may have created it.

A person who changes address at the provider keeps their account, which takes the new address.

Removing the connection signs out everybody who came in with it. Their accounts stay.

### Refused sign-ins

A person who is refused only sees a **reference**. The owners find it in **Refused sign-ins**, with the reason:

| Reason | What to do |
|---|---|
| The address is not on a verified domain | Add and verify the domain, or [invite this address](#people-from-outside-your-domains) first |
| Another organization manages the account | The person can only sign in with the provider of that organization. Invite another address |
| The provider sent no email address | Add the `email` claim to the application. In Entra ID, fill the user's **Email** field |
| The provider says the address is not verified | Mark it as verified at the provider (Keycloak: **Email verified**) |
| The provider refused the client secret | It is wrong or expired: create a new one, and save it here |
| The address belonged to another account of the provider | Say whether it is the same person or somebody else |

The last one happens when an address is given to a newcomer, or when an account was deleted and created again. Select **Decide**: the same person gets their SolidPing account back, and somebody else gets a new one. Until then, nobody opens the account of the person who left.

Super admins of the server never sign in with the provider of an organization.

## People from outside your domains

A contractor can sign in with your provider too, with an address that is not on your domains:

1. Invite the address from **Organization → Members**. The person accepts with the SolidPing account they have, or creates one.
2. Assign them to the application at your provider, with the same address.
3. They sign in with the provider. The first time, SolidPing asks them to sign in to their account their usual way and to confirm the link. After that, the provider is enough.

![The page that asks a contractor to confirm the link](/img/features/identity-provider-link.webp)

Your provider can send any address, so it never opens the account of somebody else's domain on its own. For the same reason, **this session only opens your organization**. The person signs in another way for their other organizations and to change their email, password or passkeys. In your organization they work as usual, API tokens and command line included.

When you remove the person from your organization, the provider does not let them back in: invite them again.

If your organization requires both single sign-on and two-factor authentication, turn on **Our provider asks for a second factor**, or have the person add a second factor to their account before you require single sign-on.

## Require it

Under **Single sign-on** on the same page, switch your provider on to refuse every other way of signing in to the organization. See [requiring single sign-on](./authentication.md#requiring-single-sign-on).

## Manage the accounts of a domain

Requiring single sign-on protects your organization. A person can still sign in to other organizations with a password. **Manage the accounts of this domain** goes further: every account with an address on the domain signs in with your provider only, wherever it goes in SolidPing.

![The switch on a verified domain, and the accounts it concerns](/img/features/identity-provider-managed.webp)

An owner turns it on under **Domains**, for each verified domain, once the connection is in use. The owner must be signed in with the provider, which proves that it works.

Before you confirm, the page shows who is concerned:

- the members of your organization, and those who **never signed in with the provider**. Check that each of them can: a person who was not assigned to the application, or a shared address such as `ops@acme.com`, will be locked out;
- how many other accounts use an address of the domain. They are counted, not named.

It applies at once:

- Passwords, passkeys and other providers are refused for these accounts. Sessions opened another way stop working.
- They cannot create an organization or change their address.
- Each person gets an email that names your organization and the provider.
- API tokens keep working. Nothing is deleted: turn the switch off and everybody gets their usual sign-in methods back.

A managed domain cannot be removed, and neither can the connection: stop managing the accounts first.

**If the provider is down**, the owners of your organization can still get in with a passkey, or with a password and an authenticator app. Set one of them up on an owner's account before you turn the switch on.

### Two-factor authentication

When your organization [requires two-factor authentication](./authentication.md#requiring-two-factor-authentication), people who sign in with the provider have to add a second factor in SolidPing too. If the provider already asks for one, turn on **Our provider asks for a second factor**: signing in with it then meets the requirement of your organization. It changes nothing in other organizations.

## The provider of the whole server

On a self-hosted server, a super admin finds the same form in **Server settings → Identity provider**. The differences:

- there is no domain to prove. Everybody the provider signs in can enter, as long as it says that their address is verified (`email_verified: true`);
- groups of the provider can give the super admin role, or the admin role in an organization: see [admins from IdP groups](./authentication.md#admins-from-idp-groups);
- the [`SP_OIDC_*` variables](./authentication.md#openid-connect-oidc) still work and win over the form, which shows these fields as read-only.

A provider that was set up before v0.81 is found there, already in use. Its redirect URI does not change, and people keep their accounts.

## API

`/api/v1/orgs/{org}/domains` and `/api/v1/orgs/{org}/identity-provider` are described in the [API reference](/api). An API token of an owner can add and check domains, so that Terraform creates a domain and its DNS record together. It can never change the provider, or manage the accounts of a domain.

The [audit log](../features/audit-log.md) records each domain proved, lost or managed, each change of the connection, and each account linked.
