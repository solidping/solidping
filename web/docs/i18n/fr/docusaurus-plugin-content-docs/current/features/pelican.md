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
du binaire ni de l'image Docker de SolidPing : elle se trouve dans
[`integrations/pelican/`](https://github.com/fclairamb/solidping/tree/main/integrations/pelican)
du dépôt.

## Ce qu'elle fait {#what-it-does}

| Dans le panneau | Dans SolidPing |
|---|---|
| **Connect** | Crée un contrôle `pterodactyl` du panneau avec `allServers` et la [création automatique](./discovery.md), avec une clé de l'API Client |
| Fin de l'installation d'un serveur | Liste le panneau tout de suite, sans attendre le prochain relevé |
| Suppression d'un serveur | Désactive les contrôles de ce serveur, avant que les relevés ne le remarquent |
| **Sync now** | Liste le panneau maintenant |

Seul SolidPing crée, renomme, met en pause et relance les contrôles. L'extension
n'appelle que SolidPing et n'envoie aucune télémétrie. Elle transmet l'adresse du
panneau, une clé de son API Client et l'UUID des serveurs supprimés. SolidPing lit
ensuite les noms, les nœuds et les adresses des serveurs par l'API Client du
panneau.

La clé a les droits de l'administrateur qui appuie sur **Connect** : utilisez un
administrateur dédié.

## Installation {#installation}

Construisez le zip avec `integrations/pelican/build.sh` (`jq` et `zip` requis) et
importez-le dans **Admin > Plugins**, ou copiez le dossier
`integrations/pelican/solidping` dans le répertoire `plugins/` du panneau, puis :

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
- la clé d'API dans le panneau : supprimez la clé au mémo `SolidPing` dans votre
  profil ;
- les lignes `SOLIDPING_*` du fichier `.env` du panneau.
