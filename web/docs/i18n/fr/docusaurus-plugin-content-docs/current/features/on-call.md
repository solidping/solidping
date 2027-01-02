---
sidebar_position: 5
title: Astreinte et escalade
---

# Astreinte et escalade

SolidPing peut router les incidents vers la bonne personne au bon moment grâce aux **plannings d'astreinte** et aux **politiques d'escalade**. Ensemble, ils répondent à deux questions : *qui est responsable en ce moment ?* et *que se passe-t-il si cette personne ne répond pas ?*

## Plannings d'astreinte {#on-call-schedules}

Un planning définit une rotation d'utilisateurs qui se relaient dans l'astreinte.

| Paramètre | Description |
|---------|-------------|
| Nom / Slug | Identité du planning |
| Fuseau horaire | Fuseau horaire local utilisé pour les calculs de relève (compatible avec l'heure d'été) |
| Type de rotation | `daily` ou `weekly` |
| Heure de relève | Heure de la journée à laquelle la rotation est relevée (`HH:MM`) |
| Jour de relève | Jour de la semaine pour les rotations hebdomadaires |
| Début à | Point d'ancrage de la première relève |
| Roster | Liste ordonnée des utilisateurs de la rotation |
| Heures d'astreinte | `Toujours`, ou certaines heures de la semaine (depuis la v0.82.0) |
| En dehors de ces heures | Personne, ou un autre planning qui prend le relais (depuis la v0.82.0) |

Un planning a au plus une personne d'astreinte à la fois. Sans heures d'astreinte, quelqu'un est toujours d'astreinte une fois le planning commencé.

### Heures d'astreinte {#on-call-hours}

*Depuis la v0.82.0.*

Par défaut, un planning est d'astreinte 24 heures sur 24. Choisissez **Certaines heures** pour le limiter : une ou plusieurs plages, chacune avec ses jours, un début et une fin, dans le fuseau horaire du planning. Une fin avant le début, ou égale au début, tombe le lendemain : `lundi de 18:00 à 09:00` se termine le mardi matin. Les jours de changement d'heure, les plages suivent l'heure locale.

Les heures changent qui est prévenu, pas la rotation : les relèves restent à leur heure habituelle. Avec une rotation quotidienne, les jours sans aucune heure d'astreinte sont sautés : une équipe d'astreinte du lundi au vendredi se partage donc les jours ouvrés équitablement.

Choisissez ensuite ce qui se passe **en dehors de ces heures** :

- **Un autre planning prend le relais.** Il a sa propre rotation, son fuseau et ses heures, et peut à son tour passer la main à un troisième. La politique d'escalade ne cible que le premier planning. Un planning qui reviendrait à lui-même est refusé.
- **Personne : l'appel attend** la prochaine ouverture (voir plus bas).

Le formulaire montre la semaine qui en résulte, une ligne par jour, avec les heures sans personne. Le calendrier de la page du planning montre les 14 prochains jours de la même façon : lisez le calendrier du planning que cible votre politique, car celui d'un planning qui prend le relais montre toute sa rotation, 24 heures sur 24.

Un planning qui prend le relais d'autres plannings ne peut pas être supprimé tant qu'ils l'utilisent.

### Quand personne n'est d'astreinte, l'appel attend {#when-nobody-is-on-call-the-page-waits}

Quand une étape d'escalade cible un planning en dehors de ses heures et que rien ne prend le relais, l'appel est gardé jusqu'à l'ouverture du planning. La chronologie de l'incident dit jusqu'à quand : *« Bureau : personne d'astreinte, l'appel attend jusqu'à lundi 09:00 »*.

- À l'ouverture, SolidPing vérifie de nouveau l'incident. S'il est toujours ouvert et que personne ne l'a acquitté, la personne d'astreinte à ce moment-là est prévenue, une seule fois, quel que soit le nombre de répétitions.
- Acquitter, résoudre ou mettre en veille l'incident annule l'appel en attente. Retirer l'acquittement le rétablit.
- Les autres cibles de l'étape, les étapes suivantes et les répétitions ne sont pas retardées. Pour être aussi prévenu tout de suite, ajoutez un canal ou une personne à la politique.
- Deux étapes qui attendent la même ouverture gardent leur écart : des étapes séparées de 15 minutes préviennent à 09:00 et 09:15.
- Modifier la politique ne fait pas perdre l'appel. Élargir les heures ne l'avance pas.

### Exemples {#examples}

**Un bureau et une équipe de nuit.** Créez `Nuits et week-ends`, toujours d'astreinte, puis `Bureau`, d'astreinte du lundi au vendredi de 09:00 à 18:00, avec `Nuits et week-ends` en dehors de ces heures. La politique ne cible que `Bureau`.

**Trois fuseaux horaires.** Un planning par bureau, chacun dans son propre fuseau : `Paris`, de 09:00 à 17:00, passe la main à `New York`, de 10:00 à 21:00, qui passe la main à `Singapour`, de 09:00 à 17:00. En dehors de ses heures, un planning interroge le suivant, et la politique ne cible que `Paris`. Les chevauchements ne posent pas de problème : le premier planning dans ses heures répond. Les heures qu'aucun des trois ne couvre sont hachurées dans le calendrier de `Paris`. Gardez une heure de marge, car les pays ne changent pas d'heure le même jour.

**Une personne seule.** Un planning avec un seul membre, d'astreinte tous les jours de 08:00 à 22:00, et personne en dehors de ces heures. Un incident de la nuit prévient à 08:00 s'il est toujours ouvert.

### Remplacements {#overrides}

Besoin que quelqu'un couvre une vacation ? Ajoutez un **remplacement** borné dans le temps qui remplace temporairement l'utilisateur planifié entre une heure de début et une heure de fin, avec une raison facultative. Les remplacements ont priorité sur la rotation normale. Un remplacement change la personne, jamais les heures : il ne met personne d'astreinte en dehors des heures du planning. Ajoutez-le depuis la carte **Remplacements** de la page du planning. L'ajout ou la suppression d'un remplacement est consigné dans le [journal d'audit](./audit-log.md), avec l'identité de la personne qui a effectué le changement.

### Flux iCal {#ical-feed}

Chaque planning peut publier un **flux iCal** privé, afin que les vacations d'astreinte apparaissent dans Google Calendar, Apple Calendar ou Outlook. Il montre ce que montre le calendrier du planning, remplacements et plannings qui prennent le relais compris. Le jeton du flux peut être activé, désactivé ou régénéré à tout moment.

## Politiques d'escalade {#escalation-policies}

Une politique d'escalade est une liste ordonnée d'**étapes**. Lorsqu'un incident se déclenche, la politique parcourt les étapes, en attendant entre chacune, jusqu'à ce que l'incident soit reconnu ou que la politique arrive à son terme.

### Étapes et cibles {#steps-and-targets}

Chaque étape attend un délai configurable, puis notifie une ou plusieurs **cibles** en parallèle. Une cible peut être :

| Type de cible | Notifie |
|-------------|----------|
| `user` | Un utilisateur spécifique |
| `schedule` | La personne actuellement d'astreinte pour un planning d'astreinte, ou pour celui qui prend le relais en dehors de ses heures |
| `connection` | Une connexion de notification (canal Slack, webhook, etc.) |
| `all_admins` | Tous les administrateurs de l'organisation |

Une cible doit appartenir à l'organisation de la politique : un utilisateur doit en être membre, un planning ou une intégration doit être le sien. L'enregistrement d'étapes avec une autre cible est refusé, en nommant l'étape et la cible. Une cible qui cesse d'être valide ensuite, comme un membre parti (nommé directement, ou d'astreinte via un planning), est ignorée quand l'étape se déclenche : l'incident en garde la trace, et les autres cibles et étapes continuent.

### Répétitions {#repeats}

Une politique peut **répéter** l'ensemble de sa séquence un nombre configurable de fois, avec un délai entre les répétitions — utile pour un comportement du type « continuer à paguer jusqu'à ce que quelqu'un prenne en charge ».

### Vérifier que vos politiques atteignent quelqu'un {#check-that-your-policies-reach-someone}

Une politique peut sembler complète et n'appeler personne : une étape qui cible un planning où il n'y a personne, un utilisateur parti, une intégration désactivée. Le rapport de [couverture de la supervision](./monitoring-coverage.md), dans **Organisation > Conformité**, liste les checks qui n'alertent personne, les trous de chaque politique et les membres qu'aucune politique n'atteint.

## Comment tout s'articule {#how-it-fits-together}

```mermaid
flowchart TD
    Created["Incident created"] --> S1["Escalation step 1<br/>notify on-call user (via schedule)"]
    S1 -->|wait, no ack| S2["Escalation step 2<br/>notify backup user + Slack channel"]
    S2 -->|wait, no ack| S3["Escalation step 3<br/>notify all admins"]
    S3 -.->|repeat?| S1
```

Reconnaître l'incident arrête l'escalade. Voir [Incidents](/features/incidents#acknowledge-snooze-resolve) pour l'accusation de réception, la mise en veille et la résolution.
