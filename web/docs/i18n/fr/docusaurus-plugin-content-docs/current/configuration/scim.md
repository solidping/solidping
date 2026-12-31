---
sidebar_position: 4.5
title: Provisionnement des utilisateurs (SCIM)
---

# Provisionnement des utilisateurs (SCIM)

*Since v0.81*, votre fournisseur d'identité peut gérer les membres et les équipes d'une organisation par SCIM 2.0 : il ajoute les personnes que vous affectez et leur retire l'accès dès que vous les désaffectez ou les désactivez. Sans cela, une personne partie garde son appartenance et ses jetons d'API jusqu'à ce qu'un administrateur la retire.

Cela fonctionne avec Okta, Microsoft Entra ID et tout autre client SCIM 2.0. C'est gratuit, sur le service hébergé comme sur votre propre serveur. Sur le service hébergé, [vérifiez d'abord votre domaine](./identity-provider.md#1-prove-your-domain).

SCIM gère qui a accès, pas la façon de se connecter. Associez-le à [l'authentification unique](./identity-provider.md), et [exigez-la](./authentication.md#requiring-single-sign-on), pour avoir les deux.

## Connecter un fournisseur d'identité {#connecting-an-identity-provider}

C'est le fournisseur d'identité qui appelle SolidPing. Sur votre propre serveur, il faut une adresse `https://` qu'il peut joindre, définie comme URL de base.

Un **propriétaire** ouvre **Organisation → Fournisseur d'identité → Provisionnement des utilisateurs (SCIM)**, nomme un jeton, choisit sa date d'expiration, puis **Créer un jeton**. La carte affiche deux valeurs à copier dans le fournisseur d'identité :

- l'adresse, `https://solidping.acme.com/api/v1/orgs/acme/scim/v2` ;
- le jeton, `scim_...`, affiché une seule fois. Il fonctionne sur l'adresse SCIM de cette organisation et nulle part ailleurs.

![La carte de provisionnement, avec l'adresse à copier, un jeton et le nombre de membres et d'équipes gérés](/img/features/scim-card.webp)

La carte indique aussi combien de membres et d'équipes le fournisseur d'identité gère, et la dernière utilisation de chaque jeton.

### Remplacer un jeton {#replacing-a-token}

Plusieurs jetons peuvent fonctionner en même temps : un jeton se remplace donc sans coupure.

1. Créez un nouveau jeton, avec un nom qui le distingue, comme `Okta 2027`.
2. Collez-le dans le fournisseur d'identité, et testez-y la connexion.
3. **Révoquez** le précédent. Il cesse aussitôt de fonctionner.

Un jeton n'expire pas, sauf si vous choisissez une date. Un jeton expiré est refusé et reste dans la liste, marqué **Expiré**. Révoquer le dernier jeton ne déconnecte pas le fournisseur d'identité : ses équipes restent gérées là-bas, et il reprend avec le prochain jeton que vous créez.

### Okta {#okta}

1. Dans la console d'administration Okta, ouvrez **Applications → Browse App Catalog**, cherchez *SCIM 2.0 Test App (OAuth Bearer Token)* et ajoutez-la. Ses réglages de connexion ne servent pas.
2. Dans l'application, ouvrez **Provisioning → Configure API Integration** et cochez **Enable API integration**. Collez l'adresse dans **SCIM 2.0 Base Url** et le jeton dans **OAuth Bearer Token**, choisissez **Test API Credentials**, puis enregistrez.
3. Dans **Provisioning → To App**, choisissez **Edit** et activez **Create Users**, **Update User Attributes** et **Deactivate Users**. Laissez **Sync Password** désactivé : SolidPing ignore les mots de passe.
4. Dans **Assignments**, affectez les personnes ou les groupes qui doivent avoir accès.
5. Pour créer des équipes, ouvrez **Push Groups** et choisissez les groupes. Leurs membres doivent aussi être affectés à l'application.

### Microsoft Entra ID {#microsoft-entra-id}

1. Dans le centre d'administration Entra, ouvrez **Enterprise apps → New application → Create your own application**, donnez un nom et choisissez l'option pour une application absente de la galerie.
2. Ouvrez **Provisioning → New configuration**. Collez l'adresse dans **Tenant URL** et le jeton dans **Secret token**, choisissez **Test connection**, puis **Create**.
3. Dans **Users and groups**, affectez les personnes et les groupes qui doivent avoir accès.
4. Dans **Attribute mapping**, vérifiez que `emails[type eq "work"].value` correspond à l'adresse avec laquelle les personnes se connectent. Sinon, SolidPing utilise `userName`, qui doit alors être une adresse email.
5. Essayez avec une personne via **Provision on demand**, puis choisissez **Start provisioning**. Entra envoie ses changements environ toutes les 40 minutes.

## Ce qui arrive aux personnes {#what-happens-to-people}

| Dans le fournisseur d'identité | Dans SolidPing |
|---|---|
| Affectée | Elle devient membre avec le rôle **user**, ou avec celui de [ses équipes](#teams-and-roles). Un compte est créé si l'adresse n'en a pas. |
| Affectée, déjà membre | Elle est reliée par son adresse email. Rien ne change pour elle. |
| Désaffectée, désactivée ou supprimée | Son appartenance prend fin aussitôt, ses jetons d'API et autorisations OAuth sur cette organisation sont révoqués, et elle quitte ses équipes. |
| Affectée de nouveau | Elle redevient membre, et retrouve ses équipes quand le fournisseur d'identité renvoie ses groupes. Okta le fait en quelques secondes. Ses anciens jetons restent révoqués. |

- L'adresse email doit être vérifiée dans SolidPing pour qu'un compte existant soit relié. Sinon, le fournisseur d'identité reçoit une erreur qui le dit. Sur [un domaine que vous avez vérifié](./identity-provider.md#1-prove-your-domain), le compte est relié quand même : son mot de passe, ses clés d'accès et ses jetons sont d'abord supprimés, au cas où quelqu'un d'autre l'aurait créé.
- SCIM ne modifie jamais l'adresse email, le nom ou le mot de passe d'un compte, et n'en supprime jamais : la personne peut appartenir à d'autres organisations. Un nouveau compte n'a pas de mot de passe.
- Une personne retirée ainsi ne peut pas revenir par une invitation, une demande d'adhésion, le [motif d'email](./authentication.md#restricting-registration) ou un espace Slack lié. Seul le fournisseur d'identité peut la réadmettre.
- Un nouveau compte n'y change rien : SolidPing compare aussi les adresses, sans tenir compte de la casse ni de la partie `+tag` (`alice+new@acme.com` est `alice@acme.com`). Il compare l'adresse et le `userName` envoyés par le fournisseur d'identité, et l'adresse du compte, que cette fiche conserve même après que la personne a [supprimé son compte](../features/account-data.md#delete-your-account).
- Un administrateur peut toujours retirer un membre à la main, mais le fournisseur d'identité le remet dès qu'il renvoie cette personne.
- Les super administrateurs du serveur accèdent à toutes les organisations, quoi que dise SCIM.

### Les adresses qu'il peut ajouter {#which-addresses-it-can-add}

Votre fournisseur d'identité décide pour les domaines que votre organisation a vérifiés. Pour les autres adresses :

- **Sur le service hébergé**, il ne peut gérer que des personnes déjà membres. [Invitez un prestataire](./identity-provider.md#people-from-outside-your-domains) d'abord, puis affectez-le chez le fournisseur d'identité. D'ici là, celui-ci reçoit une erreur qui nomme l'adresse.
- **Sur votre propre serveur**, il peut ajouter n'importe qui, sauf de nouveaux comptes sur un domaine qu'une autre organisation [gère](./identity-provider.md#manage-the-accounts-of-a-domain).

Si votre dernier domaine cesse d'être vérifié sur le service hébergé, votre fournisseur d'identité peut encore retirer des personnes, mais n'ajoute plus personne jusqu'à ce qu'un domaine soit de nouveau vérifié.

### Leurs sessions ouvertes {#their-open-sessions}

Quand votre fournisseur d'identité retire une personne, les sessions qu'il a ouvertes par [authentification unique](./identity-provider.md) se terminent dans toutes les organisations. Quand vous [gérez les comptes du domaine](./identity-provider.md#manage-the-accounts-of-a-domain), toutes ses sessions se terminent. Ses jetons d'API dans d'autres organisations continuent de fonctionner : c'est à ces organisations d'en décider.

### Plannings d'astreinte {#on-call-schedules}

SolidPing ne modifie pas vos plannings d'astreinte ni vos politiques d'escalade quand une personne est retirée : un changement silencieux pourrait laisser un créneau sans personne. Il envoie plutôt un email aux administrateurs de l'organisation, avec la liste des plannings et des politiques qui citent encore cette personne.

### Le dernier propriétaire {#the-last-owner}

SolidPing refuse de retirer le dernier propriétaire ou le dernier administrateur d'une organisation. Le fournisseur d'identité reçoit une erreur, et les propriétaires un email. Donnez d'abord ce rôle à quelqu'un d'autre. SCIM ne donne jamais le rôle de propriétaire.

## Équipes et rôles {#teams-and-roles}

Un groupe envoyé par le fournisseur d'identité devient une [équipe](../features/teams.md) marquée **Fournisseur d'identité**. Son nom et ses membres ne changent que là-bas. Dans SolidPing, un administrateur choisit encore :

- les groupes de contrôles qu'elle peut modifier, comme pour toute équipe ;
- le **rôle des membres** : viewer, user, admin, ou aucun.

Un membre de plusieurs de ces équipes reçoit le rôle le plus élevé. Un rôle donné à la main peut être relevé ainsi, jamais abaissé, et les propriétaires ne sont pas touchés. Quand une personne quitte l'équipe qui lui donnait son rôle, elle passe au rôle suivant, ou à **user**.

## Déconnecter {#disconnecting}

**Déconnecter** révoque tous les jetons. Les membres et les équipes restent tels quels, et vous les gérez de nouveau à la main. Les personnes que le fournisseur d'identité avait retirées sont oubliées : elles peuvent être invitées, ou revenir si l'organisation le permet.

## Journal d'audit {#audit-log}

Chaque changement figure dans le [journal d'audit](../features/audit-log.md) : `member.joined`, `member.removed`, `member.role_changed` et les événements `team.*` portent `scim` comme source, et leur auteur est **Identity provider (SCIM)**. `team.members_changed` nomme la personne qui rejoint ou quitte l'équipe, y compris pour les équipes que quitte une personne retirée. La création d'un jeton, sa révocation et la déconnexion sont consignées avec le propriétaire qui les a faites, sous `org.scim.token_created`, `org.scim.token_revoked` et `org.scim.disconnected`.

**Identity provider (SCIM)** est un compte de service. Il n'est pas membre, ne compte pas dans les utilisateurs, ne peut pas se connecter, et personne ne peut le mettre d'astreinte ni dans une politique d'escalade.

## Ce qui est pris en charge {#what-is-supported}

- `Users` et `Groups` : création, lecture, liste, `PUT`, `PATCH` et `DELETE`.
- `ServiceProviderConfig`, `ResourceTypes` et `Schemas`.
- Les filtres avec `eq` et `and`, sur `userName`, `externalId`, `emails`, `displayName`, `active` et `id` ; sur `displayName`, `externalId` et `id` pour les groupes.
- Pas pris en charge : requêtes groupées (bulk), tri, ETags, mots de passe et groupes imbriqués.
