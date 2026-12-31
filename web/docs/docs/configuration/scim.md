---
sidebar_position: 4.5
title: User provisioning (SCIM)
---

# User provisioning (SCIM)

*Since v0.81*, your identity provider can manage the members and the teams of an organization over SCIM 2.0: it adds the people you assign, and takes their access away as soon as you unassign or disable them. Without it, a person who left keeps their membership and their API tokens until an admin removes them.

It works with Okta, Microsoft Entra ID and any other SCIM 2.0 client. It is free, on the hosted service and on your own server. On the hosted service, [verify your domain](./identity-provider.md#1-prove-your-domain) first.

SCIM manages who has access, not how they sign in. Pair it with [single sign-on](./identity-provider.md), and [require it](./authentication.md#requiring-single-sign-on), to have both.

## Connecting an identity provider

The identity provider calls SolidPing. On your own server, this needs an `https://` address it can reach, set as its base URL.

An **owner** opens **Organization → Identity provider → User provisioning (SCIM)** and names a token, chooses when it expires, and selects **Create a token**. The card shows two values to copy into the identity provider:

- the address, `https://solidping.acme.com/api/v1/orgs/acme/scim/v2`;
- the token, `scim_...`, shown once. It works on the SCIM address of this organization and nowhere else.

![The provisioning card, with the address to copy, a token and the number of members and teams managed](/img/features/scim-card.webp)

The card also shows how many members and teams the identity provider manages, and when each token was last used.

### Replacing a token

Several tokens can work at the same time, so a token is replaced without a cut:

1. Create a new token, with a name that tells it apart, such as `Okta 2027`.
2. Paste it in the identity provider, and test the connection there.
3. **Revoke** the previous one. It stops working at once.

A token has no end date unless you choose one. An expired token is refused and stays in the list, marked **Expired**. Revoking the last token does not disconnect the identity provider: its teams stay managed there, and it goes on with the next token you create.

### Okta

1. In the Okta admin console, open **Applications → Browse App Catalog**, search for *SCIM 2.0 Test App (OAuth Bearer Token)* and add it. Its sign-in settings are not used.
2. In the application, open **Provisioning → Configure API Integration** and tick **Enable API integration**. Paste the address in **SCIM 2.0 Base Url** and the token in **OAuth Bearer Token**, select **Test API Credentials**, then save.
3. In **Provisioning → To App**, select **Edit** and enable **Create Users**, **Update User Attributes** and **Deactivate Users**. Leave **Sync Password** off: SolidPing ignores passwords.
4. In **Assignments**, assign the people or the groups that should have access.
5. To create teams, open **Push Groups** and pick the groups. The people in them must be assigned to the application too.

### Microsoft Entra ID

1. In the Entra admin center, open **Enterprise apps → New application → Create your own application**, give it a name and choose the option for an application that is not in the gallery.
2. Open **Provisioning → New configuration**. Paste the address in **Tenant URL** and the token in **Secret token**, select **Test connection**, then **Create**.
3. In **Users and groups**, assign the people and the groups that should have access.
4. In **Attribute mapping**, check that `emails[type eq "work"].value` is mapped to the address people sign in with. Without it, SolidPing uses `userName`, which must then be an email address.
5. Try one person with **Provision on demand**, then select **Start provisioning**. Entra sends its changes about every 40 minutes.

## What happens to people

| In the identity provider | In SolidPing |
|---|---|
| Assigned | They become a member with the **user** role, or with the role of [their teams](#teams-and-roles). An account is created when the address has none. |
| Assigned, already a member | They are linked by email address. Nothing changes for them. |
| Unassigned, disabled or deleted | Their membership ends at once, their API tokens and OAuth grants on this organization are revoked, and they leave its teams. |
| Assigned again | They are a member again, and join their teams when the identity provider sends its groups again. Okta does it within seconds. Their old tokens stay revoked. |

- The email address must be verified in SolidPing before an existing account is linked. Otherwise the identity provider gets an error that says so. On [a domain you verified](./identity-provider.md#1-prove-your-domain), the account is linked anyway: its password, its passkeys and its tokens are removed first, in case somebody else had created it.
- SCIM never changes the email address, the name or the password of an account, and never deletes one: the person may belong to other organizations. A new account has no password.
- A person removed this way cannot come back through an invitation, a membership request, the [email pattern](./authentication.md#restricting-registration) or a linked Slack workspace. Only the identity provider can let them back in.
- A new account does not change that: SolidPing also compares the addresses, whatever their case and without the `+tag` part (`alice+new@acme.com` is `alice@acme.com`). It compares the address and the `userName` the identity provider sent, and the address of the account, which this record keeps even after the person [deletes their account](../features/account-data.md#delete-your-account).
- An admin can still remove a member by hand, but the identity provider puts them back the next time it sends that person.
- Super admins of the server reach every organization, whatever SCIM says.

### Which addresses it can add

Your identity provider decides for the domains your organization verified. For the other addresses:

- **On the hosted service**, it can only manage people who are already members. [Invite a contractor](./identity-provider.md#people-from-outside-your-domains) first, then assign them in the identity provider. Until then, it gets an error that names the address.
- **On your own server**, it can add anybody, except new accounts on a domain that another organization [manages](./identity-provider.md#manage-the-accounts-of-a-domain).

If your last domain stops being verified on the hosted service, your identity provider can still remove people, but adds nobody until a domain is verified again.

### Their open sessions

When your identity provider removes somebody, the sessions it opened with [single sign-on](./identity-provider.md) end on every organization. When you [manage the accounts of the domain](./identity-provider.md#manage-the-accounts-of-a-domain), all their sessions end. Their API tokens on other organizations keep working: those organizations decide about them.

### On-call schedules

SolidPing does not change your on-call schedules and escalation policies when a person is removed: a silent change could leave a shift with nobody. It emails the admins of the organization instead, with the list of schedules and policies that still name this person.

### The last owner

SolidPing refuses to remove the last owner or the last admin of an organization. The identity provider gets an error, and the owners get an email. Make somebody else an owner first. SCIM never gives the owner role.

## Teams and roles

A group sent by the identity provider becomes a [team](../features/teams.md) marked **Identity provider**. Its name and its members can only change there. In SolidPing, an admin still chooses:

- the check groups it can edit, as for any team;
- the **role of the members**: viewer, user, admin, or none.

A member of several such teams gets the highest role. A role given by hand can be raised this way, never lowered, and owners are left alone. When a person leaves the team that gave them their role, they fall back to the next one, or to **user**.

## Disconnecting

**Disconnect** revokes every token. The members and the teams stay as they are, and you manage them by hand again. The people the identity provider had removed are forgotten, so they can be invited, or join again if the organization lets them.

## Audit log

Every change is in the [audit log](../features/audit-log.md): `member.joined`, `member.removed`, `member.role_changed` and the `team.*` events carry `scim` as their source, and their author is **Identity provider (SCIM)**. `team.members_changed` names the person who came in the team or left it, also for the teams a removed person leaves. Creating a token, revoking one and disconnecting are recorded with the owner who did it, as `org.scim.token_created`, `org.scim.token_revoked` and `org.scim.disconnected`.

**Identity provider (SCIM)** is a service account. It is not a member, takes no seat, cannot sign in, and nobody can put it on call or in an escalation policy.

## What is supported

- `Users` and `Groups`: create, read, list, `PUT`, `PATCH` and `DELETE`.
- `ServiceProviderConfig`, `ResourceTypes` and `Schemas`.
- Filters with `eq` and `and`, on `userName`, `externalId`, `emails`, `displayName`, `active` and `id`; on `displayName`, `externalId` and `id` for groups.
- Not supported: bulk requests, sorting, ETags, passwords and nested groups.
