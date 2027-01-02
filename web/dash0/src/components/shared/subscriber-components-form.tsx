import { useState } from "react";
import { useTranslation } from "react-i18next";
import type { StatusPageSection, StatusPageSubscriber } from "@/api/hooks";
import { StatusPageComponentPicker } from "@/components/shared/status-page-component-picker";
import { Button } from "@/components/ui/button";
import {
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
} from "@/components/ui/card";
import { choiceToSend, componentsOf } from "@/lib/status-page-components";

/**
 * What a webhook or Slack delivery follows. The URL and the signing secret
 * cannot be read back, so they are not fields: they stay as they are.
 */
export function SubscriberComponentsForm({
  subscriber,
  sections,
  isPending,
  onCancel,
  onSubmit,
}: {
  subscriber: StatusPageSubscriber;
  sections: StatusPageSection[] | undefined;
  isPending: boolean;
  onCancel: () => void;
  onSubmit: (request: { componentUids: string[] | null }) => void;
}) {
  const { t } = useTranslation(["statusPages", "common"]);
  const [choice, setChoice] = useState({
    wholePage: subscriber.componentUids === null,
    uids: subscriber.componentUids ?? [],
  });
  const componentUids = choiceToSend(choice, componentsOf(sections));

  return (
    <form
      onSubmit={(event) => {
        event.preventDefault();
        if (componentUids !== undefined) onSubmit({ componentUids });
      }}
      className="space-y-6"
      data-testid="subscriber-components-form"
    >
      <Card>
        <CardHeader>
          <CardTitle>{t("subscribers.follows")}</CardTitle>
          <CardDescription className="break-all">
            {t(`subscribers.channels.${subscriber.channel}`)}{" "}
            {subscriber.endpoint}
          </CardDescription>
        </CardHeader>
        <CardContent className="space-y-3">
          <StatusPageComponentPicker
            sections={sections}
            value={choice}
            onChange={setChoice}
          />
          <p className="text-xs text-muted-foreground">
            {t("subscribers.editHint")}
          </p>
        </CardContent>
      </Card>

      <div className="flex justify-end gap-2">
        <Button
          type="button"
          variant="outline"
          onClick={onCancel}
          data-testid="subscriber-components-cancel"
        >
          {t("common:cancel")}
        </Button>
        <Button
          type="submit"
          disabled={isPending || componentUids === undefined}
          data-testid="subscriber-components-save"
        >
          {isPending ? t("common:saving") : t("common:save")}
        </Button>
      </div>
    </form>
  );
}
