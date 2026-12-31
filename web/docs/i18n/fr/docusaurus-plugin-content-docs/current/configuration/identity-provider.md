---
sidebar_position: 4.2
title: Authentification unique (SSO)
description: Permettez à votre équipe de se connecter à SolidPing avec Okta, Microsoft Entra ID, Google Workspace, Keycloak ou tout fournisseur OpenID Connect.
---

# Authentification unique (SSO)

*Since v0.81*, une organisation peut avoir son propre fournisseur d'identité : ses membres se connectent à SolidPing avec leur compte d'entreprise. Cela fonctionne avec Okta, Microsoft Entra ID, Google Workspace, Keycloak et tout autre fournisseur OpenID Connect, sur le service hébergé comme sur les serveurs auto-hébergés. C'est gratuit dans toutes les offres.

## Avant de commencer {#before-you-start}

**De quelle configuration ai-je besoin ?** Sur le service hébergé, ou sur un serveur partagé par plusieurs entreprises, connectez le fournisseur à votre **organisation** : c'est cette page. Sur un serveur auto-hébergé utilisé par une seule entreprise, un super administrateur peut aussi définir un fournisseur pour **tout le serveur** dans **Paramètres du serveur → Fournisseur d'identité**. Le formulaire et le test sont les mêmes, sans domaine à prouver. Voir [le fournisseur du serveur](#the-provider-of-the-whole-server).

**Que se passe-t-il quand quelqu'un part ?** Cette personne ne peut plus se connecter avec le fournisseur dès que vous l'y désactivez. Une session déjà ouverte se termine au bout de 7 jours au plus, ou après la durée de session de votre organisation si vous en avez défini une. Ses jetons d'API continuent de fonctionner : retirez-la dans **Organisation → Membres** pour mettre fin aux deux. [SCIM](./scim.md) le fait pour vous, aussitôt.

**Et si le fournisseur est en panne ?** Les autres méthodes de connexion d'un compte continuent de fonctionner, sauf si vous [exigez l'authentification unique](./authentication.md#requiring-single-sign-on). Dans ce cas, les propriétaires peuvent encore entrer avec une clé d'accès, ou avec un mot de passe et une application d'authentification. Configurez l'une ou l'autre sur le compte d'un propriétaire avant d'activer cette exigence.

**Le fournisseur est-il joignable ?** SolidPing l'appelle pour lire ses clés et pour terminer chaque connexion. Le service hébergé ne peut pas utiliser un fournisseur qui ne répond que dans votre réseau.

## 1. Prouver votre domaine {#1-prove-your-domain}

Un **propriétaire** ouvre **Organisation → Fournisseur d'identité**, saisit le domaine des adresses email de l'entreprise (`acme.com`) et choisit **Ajouter un domaine**. La page affiche un enregistrement TXT à créer chez votre hébergeur DNS :

| Type | Nom | Valeur |
|---|---|---|
| `TXT` | `_solidping-challenge.acme.com` | `solidping-domain-verification=...` |

![Un domaine en attente de son enregistrement DNS, avec le type, le nom et la valeur à copier](/img/features/identity-provider-domain.webp)

La valeur ne change jamais : vous pouvez l'envoyer à la personne qui gère votre DNS et revenir plus tard. Choisissez ensuite **Vérifier maintenant** : la page indique si l'enregistrement est absent, correct, ou s'il contient une autre valeur.

- Laissez l'enregistrement en place. Il est vérifié chaque jour. Après trois jours sans lui, les propriétaires reçoivent un email. Après quatorze jours, le domaine n'est plus vérifié et plus personne ne se connecte grâce à lui.
- Chaque domaine se prouve séparément : `eu.acme.com` n'est pas couvert par `acme.com`.
- Les domaines de messagerie partagés, comme `gmail.com`, sont refusés.
- Un domaine appartient à une seule organisation à la fois.

## 2. Connecter le fournisseur {#2-connect-the-provider}

Dans **Connexion au fournisseur**, donnez un nom au bouton de connexion et choisissez **Configurer**. La page affiche deux adresses à copier chez votre fournisseur :

- la **Redirect URI**, dont tous les fournisseurs ont besoin ;
- l'**Initiate login URI**, qui permet de partir d'une tuile dans Okta ou dans My Apps de Microsoft. Elle est facultative.

Suivez ensuite la section de votre fournisseur, et revenez avec un client ID et un secret client.

### Okta {#okta}

1. Dans la console d'administration Okta, ouvrez **Applications → Applications → Create App Integration**. Choisissez **OIDC - OpenID Connect**, puis **Web Application**.
2. Collez la redirect URI dans **Sign-in redirect URIs**. Gardez **Authorization Code** comme seul grant type.
3. Dans **Assignments**, choisissez qui peut utiliser SolidPing, puis enregistrez.
4. Pour la tuile : dans l'onglet **General**, modifiez les réglages, passez **Login initiated by** à **Either Okta or App**, et collez l'adresse dans **Initiate login URI**.
5. Copiez le **Client ID** et le **Client secret** depuis l'onglet **General**.

Dans SolidPing, choisissez **Okta** et saisissez l'adresse de votre Okta, comme `acme.okta.com`.

### Microsoft Entra ID {#microsoft-entra-id}

1. Dans le centre d'administration Entra, ouvrez **Entra ID → App registrations → New registration**. Choisissez **Accounts in this organizational directory only**.
2. Dans **Redirect URI**, choisissez la plateforme **Web** et collez la redirect URI. Choisissez **Register**.
3. Sur la page **Overview**, copiez l'**Application (client) ID** et le **Directory (tenant) ID**.
4. Dans **Certificates & secrets**, choisissez **New client secret**, et copiez aussitôt sa **Value** : elle n'est plus affichée ensuite. Notez sa date d'expiration.
5. Dans **Token configuration**, choisissez **Add optional claim → ID** et ajoutez **email**.
6. Pour la tuile : dans **Branding & properties**, collez l'initiate login URI dans **Home page URL**.
7. Par défaut, tout votre annuaire peut utiliser l'application. Pour choisir qui le peut, ouvrez **Enterprise apps**, prenez l'application, passez **Assignment required** à **Yes** dans **Properties**, et affectez les personnes dans **Users and groups**.

Dans SolidPing, choisissez **Microsoft Entra ID**, saisissez l'ID du locataire et le client ID, ainsi que la date d'expiration du secret : les propriétaires reçoivent un email 30, 7 et 1 jours avant.

### Google Workspace {#google-workspace}

1. Dans la [console Google Cloud](https://console.cloud.google.com/auth/overview), choisissez ou créez un projet de votre organisation et ouvrez **Google Auth Platform**. Dans **Audience**, choisissez **Internal**.
2. Dans **Clients**, créez un client de type **Web application** et collez la redirect URI dans **Authorized redirect URIs**.
3. Copiez le client ID et le client secret avant de fermer la fenêtre : le secret n'est plus affiché ensuite.

Dans SolidPing, choisissez **Google Workspace**. Seuls les comptes d'un Google Workspace dont vous avez vérifié le domaine peuvent entrer. Un compte Google personnel qui utilise une adresse professionnelle est refusé.

### Keycloak {#keycloak}

1. Dans votre royaume, ouvrez **Clients → Create client**. Gardez **OpenID Connect** et choisissez un client ID, comme `solidping`.
2. Activez **Client authentication**, et gardez **Standard flow**.
3. Collez la redirect URI dans **Valid redirect URIs**, puis enregistrez.
4. Copiez le **Client Secret** depuis l'onglet **Credentials**.
5. L'adresse email de chaque utilisateur doit être marquée **Email verified** dans Keycloak. Sinon, la connexion est refusée.

Dans SolidPing, choisissez **Keycloak**, puis saisissez l'adresse du serveur, comme `https://sso.acme.com`, et le nom du royaume.

### Un autre fournisseur {#another-provider}

Choisissez **Autre (OpenID Connect)** et saisissez l'**issuer** : l'adresse qui sert `/.well-known/openid-configuration`. Enregistrez une application qui utilise le flux authorization code avec un secret client. **Avancé** contient les scopes et les noms des claims, pour un fournisseur qui n'utilise pas les noms habituels.

## 3. Tester, puis mettre en service {#3-test-then-use-it}

**Enregistrer et tester** vous envoie chez votre fournisseur, puis vous ramène sur la page. Elle montre ce que le fournisseur a envoyé et ce qu'une vraie connexion ferait pour vous : créer un compte, ouvrir le compte existant, ou refuser et pourquoi. Le test ne change rien : aucun compte, aucun lien, aucune session.

![Un test de connexion réussi, avant la mise en service](/img/features/identity-provider-test.webp)

Quand il réussit, choisissez **Mettre en service**. Les changements suivants se passent de la même façon : tout le monde continue de se connecter avec les réglages actuels jusqu'à ce que les nouveaux aient réussi un test et que vous les mettiez en service. Un mauvais secret ne peut jamais bloquer votre équipe.

## Comment les personnes se connectent {#how-people-sign-in}

- Sur la page de connexion de votre organisation, un bouton porte le nom de la connexion.
- Sur toute page de connexion, **Authentification unique (SSO)** demande l'adresse email professionnelle et trouve le fournisseur à partir de son domaine.
- Depuis la tuile dans Okta ou My Apps, si vous avez donné l'initiate login URI.

La première connexion d'une adresse d'un domaine vérifié crée le compte et fait de la personne un membre. Dans **Nouveaux membres**, choisissez son rôle (**viewer** ou **user**) et si elle rejoint l'organisation aussitôt ou attend un administrateur. Quand l'organisation n'a plus de place, un administrateur décide aussi.

Un compte qui existe déjà avec cette adresse est lié à la première connexion. Si son adresse n'a jamais été confirmée, son mot de passe, ses sessions et ses jetons d'API sont d'abord supprimés : quelqu'un d'autre a pu le créer.

Une personne qui change d'adresse chez le fournisseur garde son compte, qui prend la nouvelle adresse.

Supprimer la connexion déconnecte toutes les personnes entrées avec elle. Leurs comptes restent.

### Connexions refusées {#refused-sign-ins}

Une personne refusée ne voit qu'une **référence**. Les propriétaires la retrouvent dans **Connexions refusées**, avec la raison :

| Raison | Que faire |
|---|---|
| L'adresse n'est pas sur un domaine vérifié | Ajoutez et vérifiez le domaine, ou [invitez cette adresse](#people-from-outside-your-domains) d'abord |
| Une autre organisation gère le compte | La personne ne peut se connecter qu'avec le fournisseur de cette organisation. Invitez une autre adresse |
| Le fournisseur n'a envoyé aucune adresse email | Ajoutez le claim `email` à l'application. Dans Entra ID, remplissez le champ **Email** de l'utilisateur |
| Le fournisseur indique que l'adresse n'est pas vérifiée | Marquez-la comme vérifiée chez le fournisseur (Keycloak : **Email verified**) |
| Le fournisseur a refusé le secret client | Il est faux ou expiré : créez-en un nouveau, et enregistrez-le ici |
| L'adresse appartenait à un autre compte du fournisseur | Dites s'il s'agit de la même personne ou de quelqu'un d'autre |

Le dernier cas se produit quand une adresse est donnée à une nouvelle personne, ou quand un compte a été supprimé puis recréé. Choisissez **Décider** : la même personne retrouve son compte SolidPing, et quelqu'un d'autre en reçoit un nouveau. D'ici là, personne n'ouvre le compte de la personne partie.

Les super administrateurs du serveur ne se connectent jamais avec le fournisseur d'une organisation.

## Les personnes extérieures à vos domaines {#people-from-outside-your-domains}

Un prestataire peut aussi se connecter avec votre fournisseur, avec une adresse qui n'est pas sur vos domaines :

1. Invitez l'adresse depuis **Organisation → Membres**. La personne accepte avec le compte SolidPing qu'elle a, ou en crée un.
2. Affectez-la à l'application chez votre fournisseur, avec la même adresse.
3. Elle se connecte avec le fournisseur. La première fois, SolidPing lui demande de se connecter à son compte comme d'habitude et de confirmer le lien. Ensuite, le fournisseur suffit.

![La page qui demande à un prestataire de confirmer le lien](/img/features/identity-provider-link.webp)

Votre fournisseur peut envoyer n'importe quelle adresse : il n'ouvre donc jamais de lui-même le compte d'un domaine qui n'est pas le vôtre. Pour la même raison, **cette session n'ouvre que votre organisation**. La personne se connecte autrement pour ses autres organisations et pour changer son email, son mot de passe ou ses clés d'accès. Dans votre organisation, elle travaille normalement, jetons d'API et ligne de commande compris.

Quand vous retirez cette personne de votre organisation, le fournisseur ne la laisse pas revenir : invitez-la de nouveau.

Si votre organisation exige à la fois l'authentification unique et la double authentification, activez **Notre fournisseur demande un second facteur**, ou demandez à la personne d'ajouter un second facteur à son compte avant d'exiger l'authentification unique.

## L'exiger {#require-it}

Dans **Authentification unique (SSO)**, sur la même page, activez votre fournisseur pour refuser toute autre façon de se connecter à l'organisation. Voir [exiger l'authentification unique](./authentication.md#requiring-single-sign-on).

## Gérer les comptes d'un domaine {#manage-the-accounts-of-a-domain}

Exiger l'authentification unique protège votre organisation. Une personne peut encore se connecter à d'autres organisations avec un mot de passe. **Gérer les comptes de ce domaine** va plus loin : chaque compte dont l'adresse est sur le domaine se connecte uniquement avec votre fournisseur, partout dans SolidPing.

![L'interrupteur sur un domaine vérifié, et les comptes concernés](/img/features/identity-provider-managed.webp)

Un propriétaire l'active dans **Domaines**, pour chaque domaine vérifié, une fois la connexion en service. Il doit s'être connecté avec le fournisseur, ce qui prouve qu'il fonctionne.

Avant la confirmation, la page montre qui est concerné :

- les membres de votre organisation, et ceux qui **ne se sont jamais connectés avec le fournisseur**. Vérifiez que chacun peut le faire : une personne qui n'a pas été affectée à l'application, ou une adresse partagée comme `ops@acme.com`, perdra son accès ;
- le nombre d'autres comptes qui utilisent une adresse du domaine. Ils sont comptés, pas nommés.

L'effet est immédiat :

- Les mots de passe, les clés d'accès et les autres fournisseurs sont refusés pour ces comptes. Les sessions ouvertes autrement cessent de fonctionner.
- Ils ne peuvent ni créer une organisation ni changer leur adresse.
- Chaque personne reçoit un email qui nomme votre organisation et le fournisseur.
- Les jetons d'API continuent de fonctionner. Rien n'est supprimé : désactivez l'interrupteur et chacun retrouve ses méthodes de connexion habituelles.

Un domaine géré ne peut pas être retiré, et la connexion non plus : cessez d'abord de gérer les comptes.

**Si le fournisseur est en panne**, les propriétaires de votre organisation peuvent encore entrer avec une clé d'accès, ou avec un mot de passe et une application d'authentification. Configurez l'une ou l'autre sur le compte d'un propriétaire avant d'activer l'interrupteur.

### Double authentification {#two-factor-authentication}

Quand votre organisation [exige la double authentification](./authentication.md#requiring-two-factor-authentication), les personnes qui se connectent avec le fournisseur doivent aussi ajouter un second facteur dans SolidPing. Si le fournisseur en demande déjà un, activez **Notre fournisseur demande un second facteur** : se connecter avec lui remplit alors l'exigence de votre organisation. Cela ne change rien dans les autres organisations.

## Le fournisseur de tout le serveur {#the-provider-of-the-whole-server}

Sur un serveur auto-hébergé, un super administrateur trouve le même formulaire dans **Paramètres du serveur → Fournisseur d'identité**. Les différences :

- il n'y a pas de domaine à prouver. Toute personne que le fournisseur connecte peut entrer, du moment qu'il indique que son adresse est vérifiée (`email_verified: true`) ;
- des groupes du fournisseur peuvent donner le rôle de super administrateur, ou le rôle d'administrateur dans une organisation : voir [les administrateurs issus de groupes](./authentication.md#admins-from-idp-groups) ;
- les [variables `SP_OIDC_*`](./authentication.md#openid-connect-oidc) fonctionnent toujours et l'emportent sur le formulaire, qui affiche ces champs en lecture seule.

Un fournisseur configuré avant la v0.81 s'y trouve, déjà en service. Sa redirect URI ne change pas, et chacun garde son compte.

## API {#api}

`/api/v1/orgs/{org}/domains` et `/api/v1/orgs/{org}/identity-provider` sont décrits dans la [référence de l'API](/api). Un jeton d'API de propriétaire peut ajouter et vérifier des domaines, pour que Terraform crée ensemble un domaine et son enregistrement DNS. Il ne peut jamais changer le fournisseur, ni gérer les comptes d'un domaine.

Le [journal d'audit](../features/audit-log.md) enregistre chaque domaine prouvé, perdu ou géré, chaque changement de la connexion, et chaque compte lié.
