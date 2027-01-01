import { createFileRoute, useNavigate } from "@tanstack/react-router";
import { useTranslation } from "react-i18next";
import { useState } from "react";
import { toast } from "sonner";
import { useQueryClient } from "@tanstack/react-query";
import { useCreateMaintenanceWindow } from "@/api/hooks";
import { MaintenanceWindowForm } from "@/components/shared/maintenance-window-form";
import { apiFetch, ApiError } from "@/api/client";

export const Route = createFileRoute("/orgs/$org/maintenance-windows/new")({
  component: MaintenanceWindowNewPage,
});

function MaintenanceWindowNewPage() {
  const { t } = useTranslation("maintenanceWindows");
  const navigate = useNavigate();
  const { org } = Route.useParams();
  const queryClient = useQueryClient();
  const createWindow = useCreateMaintenanceWindow(org);
  // The checks PUT is bound to the *new* window's UID, which only exists after
  // the create call resolves. useSetMaintenanceWindowChecks bakes the UID into
  // its mutationFn at hook-construction time, so the second step is issued with
  // a direct apiFetch using the freshly created UID instead.
  const [submitting, setSubmitting] = useState(false);

  return (
    <MaintenanceWindowForm
      mode="create"
      isPending={createWindow.isPending || submitting}
      onCancel={() =>
        navigate({ to: "/orgs/$org/maintenance-windows", params: { org } })
      }
      onSubmit={async ({ window, checkUids, checkGroupUids }) => {
        setSubmitting(true);
        const hasChecks = checkUids.length > 0 || checkGroupUids.length > 0;
        // The announcement goes to the subscribers that follow what the
        // window covers, so it waits until the checks are set below.
        const notifyLater = hasChecks && window.notifySubscribers === true;
        let createdUid: string | undefined;
        try {
          const created = await createWindow.mutateAsync(
            notifyLater ? { ...window, notifySubscribers: false } : window,
          );
          createdUid = created.uid;
          // Two-step create: associate checks with a follow-up PUT now that we
          // have the new UID.
          if (hasChecks) {
            await apiFetch<void>(
              `/api/v1/orgs/${org}/maintenance-windows/${created.uid}/checks`,
              {
                method: "PUT",
                body: JSON.stringify({ checkUids, checkGroupUids }),
              },
            );
            queryClient.invalidateQueries({
              queryKey: ["maintenanceWindowChecks", org, created.uid],
            });
          }
          if (notifyLater) {
            await apiFetch<void>(
              `/api/v1/orgs/${org}/maintenance-windows/${created.uid}`,
              {
                method: "PATCH",
                body: JSON.stringify({ notifySubscribers: true }),
              },
            );
          }
          toast.success(t("toast.created"));
          navigate({
            to: "/orgs/$org/maintenance-windows/$maintenanceWindowUid",
            params: { org, maintenanceWindowUid: created.uid },
          });
        } catch (err) {
          const reason = err instanceof ApiError ? err.message : undefined;
          if (createdUid) {
            // The window exists: submitting this form again would create, and
            // maybe announce, a second one. Its edit page takes over, and
            // replaces this page so that Back does not return to the form.
            toast.warning(
              t(
                notifyLater
                  ? "toast.createdNotAnnounced"
                  : "toast.createdWithoutChecks",
              ),
              { description: reason },
            );
            navigate({
              to: "/orgs/$org/maintenance-windows/$maintenanceWindowUid/edit",
              params: { org, maintenanceWindowUid: createdUid },
              replace: true,
            });
          } else {
            toast.error(reason ?? t("toast.createFailed"));
          }
        } finally {
          setSubmitting(false);
        }
      }}
    />
  );
}
