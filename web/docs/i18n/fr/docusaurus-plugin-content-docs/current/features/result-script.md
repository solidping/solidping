---
sidebar_position: 24
title: Script de résultat
description: Jugez le résultat de n'importe quel contrôle, actif ou passif, avec quelques lignes de JavaScript.
---

# Script de résultat

*Depuis v0.81.*

Un script de résultat est du JavaScript qui s'exécute **sur le résultat d'un contrôle**. Il fonctionne
comme une [assertion JSONPath](./check-types.md#httphttps), pour les règles qu'une assertion
ne sait pas exprimer : comparer deux valeurs, calculer un taux, avertir avant la
panne, garder un nombre à tracer en graphique.

Il s'exécute sur les contrôles actifs (HTTP, MQTT, TCP...) et sur les contrôles passifs
([battement](./check-types.md#heartbeat), réception d'e-mail,
[écoute MQTT](./check-types.md#mqtt-listening)). Pour sonder quelque chose vous-même,
écrivez plutôt un [contrôle JavaScript](./javascript-checks.md).

## En écrire un {#write-one}

Ouvrez le contrôle, allez dans **Avancé**, puis **Script de résultat**. Celui-ci échoue quand
la file contient 100 messages ou plus :

<!-- test: queue -->
```js
return value.queue < 100;
```

Celui-ci donne d'abord un avertissement, dit pourquoi, et garde le nombre comme métrique :

<!-- test: temperature -->
```js
var status = "up";
if (value.temperature >= 90) {
  status = "down";
} else if (value.temperature >= 75) {
  status = "warning";
}

return {
  status: status,
  output: { message: "The boiler is at " + value.temperature + " °C" },
  metrics: { temperature: value.temperature }
};
```

Avec l'[API](/api), le CLI `sp` ou la [configuration en tant que code](./config-as-code.md),
le script est la clé `resultScript` du `config` du contrôle :

```yaml
checks:
  - slug: nightly-backup
    type: heartbeat
    period: 24h
    config:
      resultScript: |
        return value.files > 0 && value.sizeMb > 100;
```

La tâche de sauvegarde envoie ensuite ses chiffres avec le battement :

```bash
curl -X POST -H "Authorization: Bearer $TOKEN" -H "Content-Type: application/json" \
  -d '{"files": 1204, "sizeMb": 830}' \
  https://solidping.io/api/v1/heartbeat/acme/nightly-backup
```

## Ce que lit le script {#what-the-script-reads}

| Global | Contenu |
|---|---|
| `value` | Ce qui a été reçu, décodé en JSON. `null` si ce n'est pas du JSON |
| `body` | La même chose en texte, jusqu'à 1 Mio. `null` quand le contrôle n'en a pas |
| `result` | Le résultat du contrôle : `status`, `durationMs`, `metrics`, `output`, et `bodyTruncated` quand il y a un corps |

Le contenu de `value` et `body` dépend du contrôle :

| Contrôle | `value` et `body` |
|---|---|
| HTTP | Le corps de la réponse |
| MQTT qui lit un topic | Le message |
| Écoute MQTT | Le dernier message reçu depuis l'exécution précédente du contrôle du broker |
| Battement | `value` contient les données envoyées avec le battement, `body` est `null` |
| Réception d'e-mail | `body` est le début du message. L'expéditeur et l'objet sont dans `result.output` |
| Les autres | `null` : utilisez `result.output` et `result.metrics`, tels qu'affichés sur la page du contrôle |

Ils sont en lecture seule. `console.log`, `base64` et `sleep` fonctionnent comme dans un
[contrôle JavaScript](./javascript-checks.md). Il n'y a ni `http`, ni socket, ni
navigateur, ni secret : un script de résultat ne fait que calculer.

## Ce qu'il renvoie {#what-it-returns}

| Renvoyé | Effet |
|---|---|
| `true` | Le statut reste |
| `false` | Le contrôle est indisponible |
| `{ status, output, metrics }` | Chaque clé est facultative. `status` vaut `up`, `warning`, `down` ou `error` |
| Rien ou autre chose, une exception, un script trop long | Le contrôle est en erreur |

- Le script peut seulement **dégrader** le statut. Il s'exécute sur un résultat disponible
  ou en avertissement, jamais sur une panne. Pour attendre une panne, utilisez le
  [Résultat inversé](./check-types.md#inverted-result), qui s'applique après le script.
- Un contrôle a soit des assertions JSONPath, soit un script, pas les deux : reportez les assertions
  dans le script. Les règles sur le code de statut, les en-têtes et le texte du corps restent possibles avec
  un script. Elles passent d'abord, et un échec à ce stade évite l'exécution du script.
- `output.message` est la raison affichée quand le statut se dégrade.
- L'exécution est enregistrée dans la sortie du résultat, sous `resultScript`. Les métriques s'ajoutent à
  celles du contrôle, qu'elles ne remplacent jamais.
- Sur un contrôle passif, le script juge ce qui arrive. **Le silence reste jugé
  par la période** : un battement en avertissement compte comme reçu.

## Limites {#limits}

- 16 Ko de script, 1 seconde par exécution, 16 Ko de sortie et de métriques renvoyées.
- Un contrôle de battement avec un script de résultat accepte un battement par seconde en moyenne,
  avec des rafales de 30. Un battement au-delà reçoit un `429` et n'est pas enregistré.
- Un contrôle par e-mail avec un script de résultat a la même limite. Un e-mail au-delà est
  enregistré comme une erreur qui l'indique, et son script ne s'exécute pas.
- Une organisation exécute au plus 2 scripts de résultat à la fois par processus serveur, et
  20 résultats de plus peuvent attendre leur tour jusqu'à 10 secondes. Un battement au-delà
  reçoit un `503`, n'est pas enregistré et peut être renvoyé. Tout autre résultat est
  enregistré comme une erreur. Un agent d'emplacement privé exécute 4 scripts à la fois,
  sans limite sur le nombre de résultats en attente.
- Un contrôle d'écoute MQTT exécute son script une fois par exécution de son contrôle de broker, sur
  le dernier message.
- Les contrôles JavaScript, les plugins et les contrôles crawl n'ont pas de script de résultat.
- Sur un [emplacement privé](./private-locations.md), l'agent doit être en v0.81 ou
  plus récent. Un agent plus ancien n'exécuterait pas le script : ses résultats réussis sont donc
  affichés comme des erreurs qui demandent de le mettre à jour. L'agent ESP32 n'exécute pas de scripts.
