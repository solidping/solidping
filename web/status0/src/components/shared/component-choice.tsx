import { useId } from "react";
import { useTranslation } from "react-i18next";
import {
  withComponents,
  type ComponentChoiceValue,
  type FollowableSection,
} from "@/lib/component-choice";

const BOX_CLASSES = "h-4 w-4 shrink-0 accent-primary";

// Rows tall enough for a thumb (24px minimum, 40px here).
const ROW_CLASSES =
  "flex min-h-10 cursor-pointer items-center gap-2.5 rounded-md px-2 text-sm hover:bg-accent";

interface ComponentChoiceProps {
  sections: FollowableSection[];
  value: ComponentChoiceValue;
  onChange: (value: ComponentChoiceValue) => void;
  disabled?: boolean;
  /** True when nothing is ticked: says what is missing. */
  incomplete: boolean;
}

/**
 * The choice between the whole page and some of its components, in the
 * subscribe form and on the page of a subscription (spec 2027-01-01-07).
 *
 * A section is only a shortcut that ticks the components it has now, which the
 * note says: components added later are not followed.
 */
export function ComponentChoice({
  sections,
  value,
  onChange,
  disabled,
  incomplete,
}: ComponentChoiceProps) {
  const { t } = useTranslation();
  const id = useId();

  const scope = (wholePage: boolean, label: string, testId: string) => (
    <label className={ROW_CLASSES}>
      <input
        type="radio"
        name={`${id}-scope`}
        checked={value.wholePage === wholePage}
        onChange={() => onChange({ ...value, wholePage })}
        disabled={disabled}
        className={BOX_CLASSES}
        data-testid={testId}
      />
      {label}
    </label>
  );

  return (
    <fieldset className="min-w-0" data-testid="component-choice">
      <legend className="sr-only">{t("subscribe.followLegend")}</legend>
      <div className="flex flex-col sm:flex-row sm:gap-3">
        {scope(true, t("subscribe.wholePage"), "component-choice-page")}
        {scope(
          false,
          t("subscribe.someComponents"),
          "component-choice-components",
        )}
      </div>

      {!value.wholePage && (
        <div className="mt-2 rounded-md border border-border p-2">
          <div className="max-h-80 space-y-2 overflow-y-auto">
            {sections.map((section) => {
              const uids = section.components.map((c) => c.uid);
              const ticked = uids.filter((uid) => value.uids.includes(uid));

              return (
                <div key={section.uid} role="group" aria-label={section.name}>
                  <label className={`${ROW_CLASSES} font-medium`}>
                    <input
                      type="checkbox"
                      checked={ticked.length === uids.length}
                      ref={(box) => {
                        if (box) {
                          box.indeterminate =
                            ticked.length > 0 && ticked.length < uids.length;
                        }
                      }}
                      onChange={(event) =>
                        onChange(
                          withComponents(value, uids, event.target.checked),
                        )
                      }
                      disabled={disabled}
                      className={BOX_CLASSES}
                      data-testid={`component-choice-section-${section.uid}`}
                    />
                    <span className="min-w-0 break-words">{section.name}</span>
                  </label>
                  {section.components.map((component) => (
                    <label
                      key={component.uid}
                      className={`${ROW_CLASSES} ml-6`}
                    >
                      <input
                        type="checkbox"
                        checked={value.uids.includes(component.uid)}
                        onChange={(event) =>
                          onChange(
                            withComponents(
                              value,
                              [component.uid],
                              event.target.checked,
                            ),
                          )
                        }
                        disabled={disabled}
                        className={BOX_CLASSES}
                        data-testid={`component-choice-option-${component.uid}`}
                      />
                      <span className="min-w-0 break-words">
                        {component.name || t("unknown")}
                      </span>
                    </label>
                  ))}
                </div>
              );
            })}
          </div>
          <p className="mt-2 px-2 text-xs text-muted-foreground">
            {t("subscribe.laterNote")}
          </p>
        </div>
      )}

      {/* Always mounted, so a screen reader hears the text when it appears. */}
      <p
        role="status"
        className={
          incomplete ? "mt-2 px-2 text-sm text-muted-foreground" : "sr-only"
        }
        data-testid="component-choice-required"
      >
        {incomplete ? t("subscribe.chooseOne") : ""}
      </p>
    </fieldset>
  );
}
