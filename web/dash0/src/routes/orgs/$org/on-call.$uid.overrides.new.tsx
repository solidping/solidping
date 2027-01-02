import { useState } from "react";
import { createFileRoute, Link, useNavigate } from "@tanstack/react-router";
import { useTranslation } from "react-i18next";
import { ArrowLeft, Save } from "lucide-react";
import { toast } from "sonner";

import {
  useCreateOnCallOverride,
  useMembers,
  useOnCallSchedule,
  type OnCallSchedule,
} from "@/api/hooks";
import { QueryErrorView } from "@/components/shared/error-views";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import { addMinutesWall, utcToZonedInput, zonedInputToUtc } from "@/lib/maintenance-window-timezone";
import { useDocumentTitle } from "@/lib/use-document-title";

export const Route = createFileRoute("/orgs/$org/on-call/$uid/overrides/new")({
  component: NewOnCallOverridePage,
});

const ONE_DAY_MINUTES = 24 * 60;

function nowInput(timezone: string): string {
  const now = utcToZonedInput(new Date().toISOString(), timezone);
  return now ? `${now.date}T${now.time}` : "";
}

function toInstant(value: string, timezone: string): string | null {
  return zonedInputToUtc(value.slice(0, 10), value.slice(11, 16), timezone);
}

function NewOnCallOverridePage() {
  const { t } = useTranslation(["oncall", "common"]);
  useDocumentTitle(t("oncall:override.title"));
  const { org, uid } = Route.useParams();
  const { data: schedule, isLoading, error, refetch } = useOnCallSchedule(org, uid);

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

  return (
    <div className="max-w-2xl space-y-6">
      <div className="flex items-start justify-between gap-4">
        <h1 className="text-xl font-semibold tracking-tight sm:text-2xl">
          {t("oncall:override.title")}
        </h1>
        <Button
          asChild
          variant="ghost"
          size="icon"
          aria-label={t("common:back")}
          data-testid="oncall-override-back-button"
        >
          <Link
            to="/orgs/$org/on-call/$uid"
            params={{ org, uid }}
            replace
            data-testid="oncall-override-back"
          >
            <ArrowLeft />
          </Link>
        </Button>
      </div>

      <Card>
        <CardHeader>
          <CardTitle>{schedule.name}</CardTitle>
          <CardDescription>
            {t("oncall:override.description", { schedule: schedule.name })}
          </CardDescription>
        </CardHeader>
        <CardContent>
          <OverrideForm org={org} schedule={schedule} />
        </CardContent>
      </Card>
    </div>
  );
}

function OverrideForm({ org, schedule }: { org: string; schedule: OnCallSchedule }) {
  const { t } = useTranslation(["oncall", "common"]);
  const navigate = useNavigate();
  const create = useCreateOnCallOverride(org, schedule.uid);
  const { data: membersResp } = useMembers(org);

  const [userUid, setUserUid] = useState("");
  const [start, setStart] = useState(() => nowInput(schedule.timezone));
  const [end, setEnd] = useState(() => addMinutesWall(nowInput(schedule.timezone), ONE_DAY_MINUTES));
  const [reason, setReason] = useState("");
  const [submitError, setSubmitError] = useState<string | null>(null);

  const startAt = toInstant(start, schedule.timezone);
  const endAt = toInstant(end, schedule.timezone);
  const endBeforeStart = !!startAt && !!endAt && endAt <= startAt;

  // Anybody in the organization can replace somebody, not only the roster.
  const members = (membersResp?.data ?? [])
    .slice()
    .sort((a, b) => (a.name || a.email).localeCompare(b.name || b.email));

  const leave = () =>
    navigate({
      to: "/orgs/$org/on-call/$uid",
      params: { org, uid: schedule.uid },
      replace: true,
    });

  const handleSubmit = async (event: React.FormEvent) => {
    event.preventDefault();
    if (!userUid || !startAt || !endAt || endBeforeStart) return;
    setSubmitError(null);
    try {
      await create.mutateAsync({ userUid, startAt, endAt, reason: reason.trim() || undefined });
      toast.success(t("oncall:override.created"));
      void leave();
    } catch (err) {
      setSubmitError(err instanceof Error ? err.message : t("oncall:override.failed"));
    }
  };

  return (
    <form className="space-y-4" onSubmit={handleSubmit} data-testid="oncall-override-form">
      <div className="space-y-2">
        <Label htmlFor="override-member">{t("oncall:override.member")}</Label>
        <Select value={userUid} onValueChange={setUserUid}>
          <SelectTrigger id="override-member" className="w-full" data-testid="oncall-override-member">
            <SelectValue placeholder={t("oncall:override.pickMember")} />
          </SelectTrigger>
          <SelectContent>
            {members.map((member) => (
              <SelectItem key={member.userUid} value={member.userUid}>
                {member.name || member.email}
              </SelectItem>
            ))}
          </SelectContent>
        </Select>
      </div>

      <div className="grid grid-cols-1 gap-4 sm:grid-cols-2">
        <div className="space-y-2">
          <Label htmlFor="override-start">{t("oncall:override.start")}</Label>
          <Input
            id="override-start"
            data-testid="oncall-override-start"
            type="datetime-local"
            value={start}
            onChange={(e) => setStart(e.target.value)}
            required
          />
        </div>
        <div className="space-y-2">
          <Label htmlFor="override-end">{t("oncall:override.end")}</Label>
          <Input
            id="override-end"
            data-testid="oncall-override-end"
            type="datetime-local"
            value={end}
            onChange={(e) => setEnd(e.target.value)}
            aria-invalid={endBeforeStart}
            required
          />
        </div>
      </div>
      <p className="text-xs text-muted-foreground" data-testid="oncall-override-timezone">
        {t("oncall:override.timezone", { tz: schedule.timezone })}
      </p>
      {endBeforeStart && (
        <p className="text-sm text-destructive" role="alert" data-testid="oncall-override-end-error">
          {t("oncall:override.endBeforeStart")}
        </p>
      )}

      <div className="space-y-2">
        <Label htmlFor="override-reason">{t("oncall:override.reason")}</Label>
        <Input
          id="override-reason"
          data-testid="oncall-override-reason"
          value={reason}
          onChange={(e) => setReason(e.target.value)}
        />
      </div>

      {submitError && (
        <p className="text-sm text-destructive" role="alert">
          {submitError}
        </p>
      )}

      <div className="flex justify-end gap-2">
        <Button type="button" variant="outline" onClick={() => void leave()} data-testid="oncall-override-cancel">
          {t("oncall:form.cancel")}
        </Button>
        <Button
          type="submit"
          disabled={create.isPending || !userUid || !startAt || !endAt || endBeforeStart}
          data-testid="oncall-override-submit"
        >
          <Save />
          {t("oncall:form.submit")}
        </Button>
      </div>
    </form>
  );
}
