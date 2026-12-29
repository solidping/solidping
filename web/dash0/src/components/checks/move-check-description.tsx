import { Trans } from "react-i18next";

/** "Move <name> to a different group.", with the check's name in bold. */
export function MoveCheckDescription({ name }: { name: string }) {
  return (
    <Trans
      i18nKey="checks:dialog.moveCheckDescription"
      values={{ name }}
      components={{ strong: <strong data-testid="change-group-check-name" /> }}
      // <Trans> parses the interpolated string as markup: escape the name, so
      // that a check called "<b>" shows as typed.
      tOptions={{ interpolation: { escapeValue: true } }}
      shouldUnescape
    />
  );
}
