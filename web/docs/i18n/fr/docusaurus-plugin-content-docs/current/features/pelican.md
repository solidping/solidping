---
sidebar_position: 46
title: Extension Pelican
---

# Extension Pelican

*Depuis la v0.79.* Une extension du panneau [Pelican](https://pelican.dev) le
relie à SolidPing depuis le panneau lui-même : un bouton crée le
[contrôle du panneau](./check-types.md#pterodactyl), puis SolidPing crée un
contrôle par serveur et le met en pause quand le serveur est supprimé. Elle
fonctionne avec le service hébergé comme avec un serveur auto-hébergé.

L'extension demande Pelican 1.0.1 ou plus récent (1.x). Elle ne fait partie ni
du binaire ni de l'image Docker de SolidPing : elle a son propre
dépôt, [`solidping/pelican`](https://github.com/solidping/pelican), et ses propres
versions.

## Ce qu'elle fait {#what-it-does}

| Dans le panneau | Dans SolidPing |
|---|---|
| **Connect** | Crée un contrôle `pterodactyl` du panneau avec `allServers` et la [création automatique](./discovery.md), avec une clé du panneau en lecture seule |
| Fin de l'installation d'un serveur | Liste le panneau tout de suite, sans attendre le prochain relevé |
| Suppression d'un serveur | Désactive les contrôles de ce serveur, avant que les relevés ne le remarquent |
| **Sync now** | Liste le panneau maintenant |

Seul SolidPing crée, renomme, met en pause et relance les contrôles. L'extension
n'appelle que SolidPing et n'envoie aucune télémétrie. Elle transmet l'adresse du
panneau, une clé d'API en lecture seule et l'UUID des serveurs supprimés. SolidPing lit
ensuite les noms, les nœuds et les adresses des serveurs par l'API Client du
panneau.

**La clé est en lecture seule.** **Connect** crée un compte dans le panneau,
`solidping`, dont le rôle permet de lister et de voir les serveurs, et rien
d'autre. SolidPing reçoit une clé de ce compte : elle ne peut ni démarrer, ni
arrêter, ni modifier, ni supprimer un serveur, ni lire ses fichiers ou ses
variables de démarrage. Elle permet de lire la sortie de la console, ce que
SolidPing ne fait pas. Pour ne montrer que certains nœuds à SolidPing, limitez-y le
rôle `SolidPing (read only)`.

Jusqu'à la version 0.1.1, l'extension envoyait une clé qui avait les droits de
l'administrateur ayant appuyé sur **Connect** : elle pouvait donc aussi écrire.
Après la mise à jour, appuyez une fois sur **Connect** : SolidPing reçoit une clé en
lecture seule, et l'ancienne est supprimée.

## Installation {#installation}

Téléchargez `solidping-<version>.zip` depuis la
[dernière version](https://github.com/solidping/pelican/releases/latest) et
importez-le dans **Admin > Plugins**, ou décompressez-le dans le répertoire
`plugins/` du panneau, puis :

```bash
php artisan p:plugin:install solidping
```

Un **ouvrier de file d'attente** doit tourner (l'image Docker du panneau en a
un) : les appels faits à l'installation ou à la suppression d'un serveur sont mis
en file. Un SolidPing injoignable ne bloque jamais une installation ni une
suppression.

## Réglages {#settings}

Dans **Admin > Plugins**, ouvrez les réglages de SolidPing. Ils sont enregistrés
dans le fichier `.env` du panneau.

| Réglage | Par défaut | Description |
|---|---|---|
| SolidPing URL | `https://solidping.io` | Votre serveur si vous l'hébergez |
| Organization (slug) | vide | |
| Access token | vide | Jeton d'un **administrateur** de l'organisation. Jamais réaffiché : laissez vide pour le conserver |
| Follow servers automatically | activé | Désactivé : aucun appel à l'installation ou à la suppression, et SolidPing propose les serveurs au lieu de créer les contrôles |
| Private location | vide | Voir ci-dessous |

Ouvrez ensuite **Admin > SolidPing** (administrateurs racine seulement), appuyez
sur **Test connection**, puis sur **Connect**. Un nouvel appui sur **Connect** met
à jour le même contrôle avec la même clé. Refaites-le après tout changement de
réglage.

Un panneau sans aucun serveur affiche son contrôle en panne, avec un message sur la
clé, jusqu'à la création de son premier serveur.

## Un panneau sur un réseau privé {#a-panel-on-a-private-network}

Si SolidPing ne peut pas joindre le panneau, faites tourner un
[emplacement privé](./private-locations.md) à côté et indiquez-le dans **Private
location** (`@office`), avec un agent de cet emplacement en marche.

**Limite :** les secrets d'un contrôle qui ne tourne que sur un emplacement privé
sont scellés pour ses agents ; SolidPing ne peut donc pas copier la clé du panneau
sur les contrôles des serveurs. Les serveurs sont alors **proposés**, à
promouvoir par vos soins, au lieu d'être créés automatiquement.

## Désinstallation {#uninstalling}

Désinstaller l'extension laisse en place :

- les contrôles dans SolidPing : supprimez ou mettez en pause le contrôle
  `Pelican panel` et ceux des serveurs (libellé `discovery-source`) ;
- le compte dans le panneau : supprimez l'utilisateur `solidping`, ce qui supprime sa
  clé d'API, puis le rôle `SolidPing (read only)` ;
- les lignes `SOLIDPING_*` du fichier `.env` du panneau.
