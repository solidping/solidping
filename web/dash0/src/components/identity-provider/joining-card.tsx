import { useTranslation } from "react-i18next";
import { toast } from "sonner";

import {
  useIdentityProvider,
  useIdentityProviderMutations,
  type ConnectionUpdate,
  type JoinMode,
  type JoinRole,
} from "@/api/identity-provider";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import { Field } from "./field";
import { errorText } from "./messages";

const ROLES: JoinRole[] = ["user", "viewer"];
const MODES: JoinMode[] = ["auto", "approval"];

/** How the people of the domains join at their first sign-in. */
export function JoiningCard({ org }: { org: string }) {
  const { t } = useTranslation(["identityProvider", "org"]);
  const { data: connection } = useIdentityProvider({ org });
  const { update } = useIdentityProviderMutations({ org });

  if (!connection) return null;

  const save = (change: ConnectionUpdate) =>
    update.mutate(change, { onError: (err) => toast.error(errorText(err)) });

  return (
    <Card data-testid="joining-card">
      <CardHeader>
        <CardTitle>{t("joining.title")}</CardTitle>
        <CardDescription>{t("joining.description")}</CardDescription>
      </CardHeader>
      <CardContent className="flex flex-col gap-4 sm:flex-row">
        <Field id="join-mode" label={t("joining.mode")}>
          <Select
            value={connection.joinMode}
            onValueChange={(joinMode) => save({ joinMode: joinMode as JoinMode })}
            disabled={update.isPending}
          >
            <SelectTrigger id="join-mode" className="w-full sm:w-64" data-testid="join-mode">
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              {MODES.map((mode) => (
                <SelectItem key={mode} value={mode} data-testid={`join-mode-${mode}`}>
                  {t(`joining.${mode}`)}
                </SelectItem>
              ))}
            </SelectContent>
          </Select>
        </Field>
        <Field id="join-role" label={t("joining.role")}>
          <Select
            value={connection.joinRole}
            onValueChange={(joinRole) => save({ joinRole: joinRole as JoinRole })}
            disabled={update.isPending}
          >
            <SelectTrigger id="join-role" className="w-full sm:w-48" data-testid="join-role">
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              {ROLES.map((role) => (
                <SelectItem key={role} value={role} data-testid={`join-role-${role}`}>
                  {t(`org:members.role.${role}`)}
                </SelectItem>
              ))}
            </SelectContent>
          </Select>
        </Field>
      </CardContent>
    </Card>
  );
}
