import { useMemo, useState } from "react";
import { createFileRoute, Link, useNavigate } from "@tanstack/react-router";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";
import { ArrowLeft, Calendar, Pencil, Plus, Trash2 } from "lucide-react";

import {
  useOnCallSchedule,
  useOnCallSchedules,
  useOnCallSchedulePreview,
  useOnCallScheduleOverrides,
  useDeleteOnCallSchedule,
  useDeleteOnCallOverride,
  useEnableOnCallICalFeed,
  useDisableOnCallICalFeed,
  useRotateOnCallICalFeed,
  useMembers,
} from "@/api/hooks";
import {
  EmailOnlyBadge,
  useEmailOnlyUserUids,
} from "@/components/notifications/member-coverage";
import { OnCallCalendar } from "@/components/oncall/on-call-calendar";
import { useOnCallNow } from "@/components/oncall/on-call-now";
import { apiErrorText, currentShift, formatHoursRange, formatWhen } from "@/lib/on-call";
import { Button } from "@/components/ui/button";
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from "@/components/ui/alert-dialog";
import {
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
} from "@/components/ui/card";
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/ui/table";
import { QueryErrorView } from "@/components/shared/error-views";

export const Route = createFileRoute("/orgs/$org/on-call/$uid/")({
  component: OnCallDetailPage,
});

function OnCallDetailPage() {
  const { t, i18n } = useTranslation(["oncall", "common"]);
  const { org, uid } = Route.useParams();
  const navigate = useNavigate();

  const {
    data: schedule,
    isLoading,
    error,
    refetch,
  } = useOnCallSchedule(org, uid);
  const { data: schedules } = useOnCallSchedules(org);
  const onCallNow = useOnCallNow();
  const { data: slots } = useOnCallSchedulePreview(org, uid);
  const { data: overrides } = useOnCallScheduleOverrides(org, uid);
  const { data: membersResp } = useMembers(org);

  const deleteMutation = useDeleteOnCallSchedule(org);
  const deleteOverride = useDeleteOnCallOverride(org, uid);
  const enableFeed = useEnableOnCallICalFeed(org, uid);
  const disableFeed = useDisableOnCallICalFeed(org, uid);
  const rotateFeed = useRotateOnCallICalFeed(org, uid);
  const [feedURL, setFeedURL] = useState<string | null>(null);
  const [deleteOpen, setDeleteOpen] = useState(false);

  // Same signal as the schedule editor: this page is where an admin reviews who
  // is actually on the hook, so a rostered member nothing but email can reach
  // has to be visible here too — not just while editing the roster.
  const emailOnlyUsers = useEmailOnlyUserUids(org);

  const userByUID = useMemo(() => {
    const m = new Map<string, string>();
    for (const member of membersResp?.data ?? []) {
      m.set(member.userUid, member.name || member.email);
    }
    return m;
  }, [membersResp]);

  if (error) {
    return (
      <QueryErrorView
        error={error}
        org={org}
        resource={t("oncall:list.title")}
        onRetry={() => refetch()}
      />
    );
  }

  if (isLoading || !schedule) {
    return <div className="p-6 text-muted-foreground">{t("oncall:detail.previewLoading")}</div>;
  }

  const handleConfirmDelete = async () => {
    setDeleteOpen(false);
    try {
      await deleteMutation.mutateAsync(uid);
    } catch (err) {
      // A schedule that takes over from others cannot go: the answer names them.
      toast.error(apiErrorText(err, t("oncall:errors.deleteFailed")));
      return;
    }
    navigate({ to: "/orgs/$org/on-call", params: { org } });
  };

  const handleEnableFeed = async () => {
    const result = await enableFeed.mutateAsync();
    setFeedURL(result.url);
  };

  const handleRotateFeed = async () => {
    if (!confirm(t("oncall:detail.ical.rotateConfirmBody"))) return;
    const result = await rotateFeed.mutateAsync();
    setFeedURL(result.url);
  };

  const handleDisableFeed = async () => {
    await disableFeed.mutateAsync();
    setFeedURL(null);
  };

  const all = schedules ?? [];
  const takesOverFrom = all.filter((s) => s.offHoursScheduleUid === uid);
  const next = all.find((s) => s.uid === schedule.offHoursScheduleUid);
  // The preview starts now, unless the schedule has not started.
  const shift =
    schedule.currentlyOnCall || schedule.nextActiveAt ? currentShift(slots ?? []) : null;
  const nameOf = (userUid: string | null) =>
    userUid === null ? t("oncall:detail.nobody") : (userByUID.get(userUid) ?? userUid);

  const formatInZone = (iso: string) =>
    new Date(iso).toLocaleString(i18n.language, {
      timeZone: schedule.timezone,
      dateStyle: "medium",
      timeStyle: "short",
    });

  return (
    <div className="space-y-6">
      {/*
        Same wrapping as PageHeader: on a phone the title takes the whole row
        and the actions drop below it, instead of squeezing it to nothing.
        From sm up they share the row when both fit.
      */}
      <div className="flex flex-wrap items-start gap-4">
        <div className="min-w-0 flex-1 basis-full sm:basis-40">
          <h1
            className="text-xl font-semibold tracking-tight sm:text-2xl"
            data-testid="oncall-detail-title"
          >
            {schedule.name}
          </h1>
          <p
            className="text-muted-foreground text-sm"
            data-testid="oncall-detail-description"
          >
            {schedule.timezone} ·{" "}
            {schedule.rotationType === "daily"
              ? t("oncall:detail.handoffDaily", { time: schedule.handoffTime })
              : t("oncall:detail.handoffWeekly", {
                  weekday: t(
                    `oncall:form.weekday${(["Mon", "Tue", "Wed", "Thu", "Fri", "Sat", "Sun"] as const)[
                      schedule.handoffWeekday ?? 0
                    ]}`,
                  ),
                  time: schedule.handoffTime,
                })}
          </p>
          {schedule.activeHours && (
            <div className="text-sm text-muted-foreground" data-testid="oncall-detail-hours">
              {schedule.activeHours.map((range, idx) => (
                <p key={idx}>{formatHoursRange(range, i18n.language)}</p>
              ))}
              <p>
                {next ? (
                  <Link
                    to="/orgs/$org/on-call/$uid"
                    params={{ org, uid: next.uid }}
                    className="text-primary hover:underline"
                    data-testid="oncall-detail-next-schedule"
                  >
                    {t("oncall:detail.offHours", { name: next.name })}
                  </Link>
                ) : (
                  t("oncall:detail.offHours", { name: t("oncall:form.offHoursNobody") })
                )}
              </p>
            </div>
          )}
          {takesOverFrom.map((s) => (
            <p key={s.uid} className="text-sm">
              <Link
                to="/orgs/$org/on-call/$uid"
                params={{ org, uid: s.uid }}
                className="text-primary hover:underline"
                data-testid="oncall-takes-over-from"
              >
                {t("oncall:detail.takesOverFrom", { name: s.name })}
              </Link>
            </p>
          ))}
        </div>
        <div
          className="flex max-w-full shrink-0 flex-wrap items-center gap-2 sm:ml-auto"
          data-testid="oncall-detail-actions"
        >
          <Button
            asChild
            variant="ghost"
            size="icon"
            aria-label={t("oncall:detail.back")}
          >
            <Link to="/orgs/$org/on-call" params={{ org }}>
              <ArrowLeft />
            </Link>
          </Button>
          <Button asChild variant="outline" aria-label={t("oncall:detail.edit")}>
            <Link
              to="/orgs/$org/on-call/$uid/edit"
              params={{ org, uid }}
              data-testid="oncall-edit-button"
            >
              <Pencil />
              <span className="hidden sm:inline">{t("oncall:detail.edit")}</span>
            </Link>
          </Button>
          <Button
            variant="destructive"
            aria-label={t("oncall:detail.delete")}
            onClick={() => setDeleteOpen(true)}
          >
            <Trash2 />
            <span className="hidden sm:inline">{t("oncall:detail.delete")}</span>
          </Button>
        </div>
      </div>

      <Card>
        <CardHeader>
          <CardTitle className="flex items-center gap-2">
            <Calendar className="h-5 w-5" />
            {t("oncall:list.currentlyOnCall")}
          </CardTitle>
        </CardHeader>
        <CardContent>
          <p
            className={
              schedule.currentlyOnCall ? "text-2xl font-medium" : "text-muted-foreground"
            }
            data-testid="oncall-detail-now"
          >
            {onCallNow(schedule, all)}
          </p>
          {shift && shift.nextUserUid !== undefined && (
            <p className="text-sm text-muted-foreground" data-testid="oncall-detail-next">
              {t("oncall:detail.until", {
                when: formatWhen(shift.until, schedule.timezone, i18n.language),
              })}
              {", "}
              {t("oncall:detail.then", { name: nameOf(shift.nextUserUid) })}
            </p>
          )}
        </CardContent>
      </Card>

      <Card>
        <CardHeader>
          <CardTitle>{t("oncall:detail.previewTitle")}</CardTitle>
          {takesOverFrom.length > 0 && (
            <CardDescription data-testid="oncall-takes-over-hint">
              {t("oncall:detail.takesOverHint")}
            </CardDescription>
          )}
        </CardHeader>
        <CardContent>
          {!slots || slots.length === 0 ? (
            <p className="text-muted-foreground text-sm">
              {t("oncall:detail.noUsers")}
            </p>
          ) : (
            <OnCallCalendar slots={slots} timezone={schedule.timezone} names={userByUID} />
          )}
        </CardContent>
      </Card>

      <Card>
        <CardHeader>
          <CardTitle>{t("oncall:detail.users")}</CardTitle>
        </CardHeader>
        <CardContent>
          {!schedule.userUids || schedule.userUids.length === 0 ? (
            <p className="text-sm text-muted-foreground">
              {t("oncall:detail.noUsers")}
            </p>
          ) : (
            <ol className="space-y-1">
              {schedule.userUids.map((uid, idx) => (
                <li
                  key={uid}
                  data-testid="oncall-roster-member"
                  data-user-uid={uid}
                  // flex-wrap so the badge drops to its own line on narrow
                  // screens instead of squeezing the name off the row.
                  className="flex flex-wrap items-center gap-2 text-sm"
                >
                  <span className="text-muted-foreground w-6 text-right">{idx + 1}.</span>
                  <span>{userByUID.get(uid) ?? uid}</span>
                  {emailOnlyUsers.has(uid) && <EmailOnlyBadge />}
                </li>
              ))}
            </ol>
          )}
        </CardContent>
      </Card>

      <Card>
        <CardHeader>
          <div className="flex flex-wrap items-center justify-between gap-2">
            <CardTitle>{t("oncall:detail.overrides")}</CardTitle>
            <Button asChild variant="outline" size="sm" data-testid="oncall-add-override-button">
              <Link
                to="/orgs/$org/on-call/$uid/overrides/new"
                params={{ org, uid }}
                data-testid="oncall-add-override"
              >
                <Plus />
                {t("oncall:detail.addOverride")}
              </Link>
            </Button>
          </div>
        </CardHeader>
        <CardContent>
          {!overrides || overrides.length === 0 ? (
            <p className="text-sm text-muted-foreground py-2">
              {t("oncall:detail.noOverrides")}
            </p>
          ) : (
            <Table>
              <TableHeader>
                <TableRow>
                  <TableHead>{t("oncall:override.member")}</TableHead>
                  <TableHead>{t("oncall:override.period")}</TableHead>
                  <TableHead className="w-12" />
                </TableRow>
              </TableHeader>
              <TableBody>
                {overrides.map((o) => (
                  <TableRow key={o.uid} data-testid="oncall-override-row">
                    <TableCell>
                      {userByUID.get(o.userUid) ?? o.userUid}
                      {o.reason && (
                        <p className="text-xs text-muted-foreground">{o.reason}</p>
                      )}
                    </TableCell>
                    <TableCell className="whitespace-normal text-sm text-muted-foreground">
                      {t("oncall:detail.overrideRange", {
                        from: formatInZone(o.startAt),
                        to: formatInZone(o.endAt),
                      })}
                    </TableCell>
                    <TableCell>
                      <Button
                        size="icon"
                        variant="ghost"
                        className="text-destructive hover:text-destructive"
                        data-testid="oncall-override-delete"
                        onClick={() => deleteOverride.mutate(o.uid)}
                        aria-label={t("oncall:detail.removeOverride")}
                      >
                        <Trash2 className="h-4 w-4" />
                      </Button>
                    </TableCell>
                  </TableRow>
                ))}
              </TableBody>
            </Table>
          )}
        </CardContent>
      </Card>

      <Card>
        <CardHeader>
          <CardTitle>{t("oncall:detail.ical.title")}</CardTitle>
          <CardDescription>{t("oncall:detail.ical.description")}</CardDescription>
        </CardHeader>
        <CardContent className="space-y-3">
          {schedule.icalEnabled || feedURL ? (
            <>
              {feedURL && (
                <div className="space-y-1">
                  <p className="text-xs text-muted-foreground">
                    {t("oncall:detail.ical.url")}
                  </p>
                  <code className="block text-xs bg-muted p-2 rounded break-all">
                    {feedURL}
                  </code>
                </div>
              )}
              <div className="flex gap-2">
                <Button variant="outline" size="sm" onClick={handleRotateFeed}>
                  {t("oncall:detail.ical.rotate")}
                </Button>
                <Button variant="outline" size="sm" onClick={handleDisableFeed}>
                  {t("oncall:detail.ical.disable")}
                </Button>
              </div>
            </>
          ) : (
            <Button onClick={handleEnableFeed} disabled={enableFeed.isPending}>
              {t("oncall:detail.ical.enable")}
            </Button>
          )}
        </CardContent>
      </Card>

      <p className="text-xs text-muted-foreground italic">
        {t("oncall:detail.v1Notes")}
      </p>

      <AlertDialog open={deleteOpen} onOpenChange={setDeleteOpen}>
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>
              {t("oncall:detail.deleteConfirmTitle", { name: schedule.name })}
            </AlertDialogTitle>
            <AlertDialogDescription>
              {t("oncall:detail.deleteConfirmBody")}
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel>{t("oncall:form.cancel")}</AlertDialogCancel>
            <AlertDialogAction onClick={handleConfirmDelete}>
              {t("oncall:detail.deleteConfirmAction")}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </div>
  );
}
