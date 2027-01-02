import { useId } from "react";
import { useTranslation } from "react-i18next";
import type { StatusPageSection } from "@/api/hooks";
import { Checkbox } from "@/components/ui/checkbox";
import { SegmentedControl } from "@/components/ui/segmented-control";
import {
  choiceToSend,
  componentsOf,
  sectionComponents,
  sectionsWithComponents,
  withComponents,
  type ComponentChoice,
} from "@/lib/status-page-components";

const ROW_CLASSES =
  "flex min-h-9 cursor-pointer items-center gap-2.5 rounded-md px-2 text-sm hover:bg-accent";

/**
 * The choice between a whole status page and some of its components, for what a
 * webhook or Slack delivery follows (spec 2027-01-01-07).
 *
 * A section only ticks the components it has now: the note says that the ones
 * added later are not followed. The caller reads `choiceToSend`, which is
 * undefined while nothing is ticked, and disables its button.
 */
export function StatusPageComponentPicker({
  sections,
  value,
  onChange,
}: {
  sections: StatusPageSection[] | undefined;
  value: ComponentChoice;
  onChange: (value: ComponentChoice) => void;
}) {
  const { t } = useTranslation("statusPages");
  const id = useId();
  const incomplete =
    choiceToSend(value, componentsOf(sections)) === undefined;

  return (
    <div className="space-y-2" data-testid="status-page-component-picker">
      <SegmentedControl
        aria-label={t("subscribers.follows")}
        value={value.wholePage ? "page" : "components"}
        onValueChange={(scope) =>
          onChange({ ...value, wholePage: scope === "page" })
        }
        options={[
          {
            value: "page",
            label: t("subscribers.wholePage"),
            testId: "component-picker-page",
          },
          {
            value: "components",
            label: t("subscribers.someComponents"),
            testId: "component-picker-components",
          },
        ]}
      />

      {!value.wholePage && (
        <div className="rounded-md border p-2">
          <div className="max-h-80 space-y-2 overflow-y-auto">
            {sectionsWithComponents(sections).map((section) => {
              const components = sectionComponents(section);
              const uids = components.map((component) => component.uid);
              const ticked = uids.filter((uid) => value.uids.includes(uid));

              return (
                <div key={section.uid} role="group" aria-label={section.name}>
                  <label
                    htmlFor={`${id}-${section.uid}`}
                    className={`${ROW_CLASSES} font-medium`}
                  >
                    <Checkbox
                      id={`${id}-${section.uid}`}
                      checked={
                        ticked.length === uids.length
                          ? true
                          : ticked.length > 0
                            ? "indeterminate"
                            : false
                      }
                      onCheckedChange={(checked) =>
                        onChange(withComponents(value, uids, checked === true))
                      }
                      data-testid={`component-picker-section-${section.uid}`}
                    />
                    <span className="min-w-0 break-words">{section.name}</span>
                  </label>
                  {components.map((component) => (
                    <label
                      key={component.uid}
                      htmlFor={`${id}-${component.uid}`}
                      className={`${ROW_CLASSES} ml-6`}
                    >
                      <Checkbox
                        id={`${id}-${component.uid}`}
                        checked={value.uids.includes(component.uid)}
                        onCheckedChange={(checked) =>
                          onChange(
                            withComponents(
                              value,
                              [component.uid],
                              checked === true,
                            ),
                          )
                        }
                        data-testid={`component-picker-option-${component.uid}`}
                      />
                      <span className="min-w-0 break-words">
                        {component.name || t("subscribers.unnamedComponent")}
                      </span>
                    </label>
                  ))}
                </div>
              );
            })}
          </div>
          <p className="mt-2 px-2 text-xs text-muted-foreground">
            {t("subscribers.laterNote")}
          </p>
        </div>
      )}

      {/* Always mounted, so a screen reader hears the text when it appears. */}
      <p
        role="status"
        className={incomplete ? "text-sm text-muted-foreground" : "sr-only"}
        data-testid="component-picker-required"
      >
        {incomplete ? t("subscribers.chooseOne") : ""}
      </p>
    </div>
  );
}
