import type { ReportSchedule } from "@/api/hooks";

/**
 * Whether the schedule has recipients the server did not send: a viewer only
 * gets their number. An empty list with a count of 0 is a schedule that really
 * has none.
 */
export function hasHiddenRecipients(
  schedule: Pick<ReportSchedule, "recipients" | "recipientCount"> | undefined,
): boolean {
  return !!schedule && schedule.recipients.length === 0 && schedule.recipientCount > 0;
}
