---
sidebar_position: 2
title: Alertes entrantes
---

# Alertes entrantes

*Depuis la v0.82.*

Alertmanager, Grafana, Datadog, OpenObserve ou un script peuvent confier leurs alertes à SolidPing. L'alerte ouvre un incident, qui prévient comme les autres : canaux par défaut, politique d'escalade, rappels, prise en charge. La fin de l'alerte clôture l'incident.

## Créer une source {#create-a-source}

1. Ouvrez **Intégrations**, **Ajouter une intégration**, et choisissez **Alertes entrantes**.
2. Donnez-lui un nom et, si besoin, une politique d'escalade. Sans elle, la politique par défaut de l'organisation est utilisée. Deux équipes avec deux politiques ont besoin de deux sources.
3. La page de la source affiche son **adresse**, son **jeton**, et un onglet par outil avec la configuration déjà remplie.

Seul un administrateur peut lire le jeton. L'adresse contient le slug de la source, qui ne change pas quand vous la renommez.

La page vous avertit quand personne ne serait prévenu : l'organisation n'a aucun canal par défaut, et ni la source ni l'organisation n'a de politique d'escalade.

## Alertmanager {#alertmanager}

```yaml
route:
  receiver: solidping
  group_by: [alertname, service]
receivers:
  - name: solidping
    webhook_configs:
      - url: https://solidping.io/api/v1/alerts/acme/prometheus-prod
        http_config:
          authorization:
            credentials: spa_…
```

Gardez `group_by` : sans lui, une route est un seul groupe, et toutes ses alertes partagent un incident.

## Grafana {#grafana}

Créez un point de contact de type **Webhook**. Collez l'adresse dans **URL**, et le jeton dans **Authorization Header, Credentials**. Dirigez ensuite une politique de notification vers ce point de contact.

Le bouton **Test** de Grafana ouvre un vrai incident que personne ne clôture. Résolvez-le vous-même.

## Datadog {#datadog}

Dans l'intégration Webhooks, créez un webhook avec l'adresse, ce contenu :

```json
{
  "status": "$ALERT_TRANSITION",
  "groupKey": "$ALERT_CYCLE_KEY",
  "title": "$EVENT_TITLE",
  "message": "$TEXT_ONLY_MSG",
  "externalURL": "$LINK"
}
```

et ces en-têtes personnalisés :

```json
{"Authorization": "Bearer spa_…"}
```

Ajoutez ensuite `@webhook-<nom>` au message de vos moniteurs.

## OpenObserve {#openobserve}

Créez un modèle de type **Web Hook** :

```json
{
  "status": "{alert_status}",
  "groupKey": "{episode_id}",
  "title": "{alert_name}",
  "message": "{rows}",
  "externalURL": "{alert_url}"
}
```

Créez ensuite une destination qui l'utilise, avec la méthode POST, l'adresse et l'en-tête `Authorization: Bearer spa_…`.

- Activez **Notify on recovery** dans l'alerte. L'option est désactivée par défaut, existe depuis OpenObserve 1.1.0 et est refusée sur les alertes en temps réel. Sans elle, OpenObserve n'annonce jamais la fin : ses rappels mettent à jour le même incident, et une personne doit le résoudre.
- `{rows}` est vide tant que l'alerte n'a pas de modèle de ligne (row template).
- OpenObserve refuse une destination sur une adresse privée. Si votre SolidPing en a une, ajoutez-la à `ZO_SSRF_ALLOWED_HOSTS` (un nom) ou à `ZO_SSRF_ALLOWED_CIDRS` (une adresse IP) sur le serveur OpenObserve.

## Autre outil {#anything-else}

Tout outil capable d'envoyer une requête JSON convient :

```bash
curl https://solidping.io/api/v1/alerts/acme/prometheus-prod \
  -H "Authorization: Bearer spa_…" \
  -d '{"status": "firing", "groupKey": "backup-db", "title": "Backup is late"}'
```

Envoyez `"status": "resolved"` avec le même `groupKey` pour clôturer l'incident.

Un outil qui ne peut pas définir d'en-tête peut mettre le jeton dans l'adresse : `?token=spa_…`. Préférez l'en-tête, car les adresses finissent souvent dans des journaux.

## Ce qui est lu {#fields}

Le format est le webhook d'Alertmanager. Chaque champ est facultatif, et les autres sont ignorés.

| Champ | Utilisation |
|-------|-------------|
| `status` | `resolved`, `ok` et `recovered`, quelle que soit la casse, clôturent l'incident. Toute autre valeur, ou aucune, compte comme une alerte active |
| `groupKey` | Relie la fin d'une alerte à son début. Sans lui, c'est le titre qui le fait |
| `title`, sinon `commonAnnotations.summary`, sinon `commonLabels.alertname` | Titre, coupé à 150 caractères |
| `message`, sinon `commonAnnotations.description` | Description, coupée à 3 000 caractères |
| `externalURL` | Le lien « Ouvrir dans », `http` et `https` seulement |
| `alerts[]` | La liste des alertes de l'incident, 50 au plus : `status`, `labels`, `annotations.summary`, `startsAt`, `generatorURL` |

## Quand un incident s'ouvre et se clôture {#rules}

| Cas | Ce qui se passe |
|-----|-----------------|
| Nouvelle alerte | Un incident s'ouvre, prévient les canaux par défaut et démarre l'escalade |
| L'alerte est déjà ouverte | La liste des alertes est mise à jour. Personne n'est prévenu de nouveau, et la prise en charge et la mise en veille sont conservées |
| Une machine du groupe se rétablit | La liste est mise à jour, et l'incident reste ouvert |
| L'alerte se termine | L'incident est résolu, et sa fin est annoncée |
| Vous le résolvez et l'alerte est toujours active | Le prochain rappel de l'outil ouvre un nouvel incident. Alertmanager rappelle toutes les 4 heures par défaut |
| La fin n'arrive jamais | L'incident reste ouvert jusqu'à ce qu'une personne le résolve |
| L'alerte revient après sa fin | Un nouvel incident s'ouvre |
| La source est supprimée ou désactivée | Ses incidents ouverts sont clôturés, puisque leur fin ne peut plus arriver |
| Une fenêtre de maintenance est ouverte | Rien ne change : les fenêtres couvrent les contrôles. Utilisez les silences de l'outil |

Le titre et la description sont écrits à l'ouverture de l'incident, et l'outil ne les change plus ensuite.

Une machine qui rejoint un groupe ouvert ne prévient pas de nouveau. C'est l'outil qui choisit les groupes, par exemple avec `group_by` dans Alertmanager.

## Réponses {#answers}

| Réponse | Quand |
|---------|-------|
| 200 | `{"result": "opened", "incidentUid": "…"}`, et aussi `updated`, `resolved` et `ignored` (la fin d'une alerte qui n'est pas ouverte) |
| 400 | Le corps n'est pas un objet JSON |
| 401 | Jeton faux ou absent, ou source inconnue |
| 403 | La source est désactivée |
| 413 | Le corps dépasse 1 Mio |
| 429 | 100 incidents de cette source sont ouverts, et cette alerte en ouvrirait un de plus |
| 5xx | SolidPing a échoué. Renvoyer la même alerte est sans danger |

L'adresse n'est pas soumise à la limite générale de requêtes.

## Remplacer un jeton {#replace-a-token}

1. Créez une seconde source.
2. Dirigez l'outil vers son adresse et son jeton.
3. Supprimez la première source. Ses incidents ouverts sont clôturés, et le prochain rappel d'une alerte toujours active en ouvre un nouveau sur la seconde source.
