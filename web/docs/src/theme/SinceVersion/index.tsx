import React, { type ReactNode } from "react";
import Link from "@docusaurus/Link";
import { useLocation } from "@docusaurus/router";
import { translate } from "@docusaurus/Translate";
import useIsBrowser from "@docusaurus/useIsBrowser";

import { supportFor, type Support } from "../../lib/version";

function titleFor(support: Support, version: string): string {
  switch (support) {
    case "supported":
      return translate(
        {
          id: "sinceVersion.supported",
          message: "This applies to your version: it came with v{version}. Read the changelog.",
        },
        { version },
      );
    case "unsupported":
      return translate(
        {
          id: "sinceVersion.unsupported",
          message: "Your version is too old for this: it needs v{version} or later. Read the changelog.",
        },
        { version },
      );
    default:
      return translate(
        { id: "sinceVersion.unknown", message: "Read the changelog of v{version}" },
        { version },
      );
  }
}

/**
 * The "Since v0.78" badge, written by src/remark/sinceVersion.ts. With
 * `?version=0.77.0` in the address it says whether that version is recent
 * enough. The static page cannot know the query, so the first render is always
 * the neutral one.
 */
export default function SinceVersion({
  version,
  to,
  align,
  children,
}: {
  version: string;
  to: string;
  /** Right edge of the text beside it, or of a line of its own. Inline without it. */
  align?: "text" | "line";
  children: ReactNode;
}): ReactNode {
  const { search } = useLocation();
  const isBrowser = useIsBrowser();
  const support = isBrowser ? supportFor(version, search) : "unknown";

  return (
    <Link
      to={to}
      className="sp-since"
      data-align={align}
      data-support={support}
      title={titleFor(support, version)}
    >
      {children}
    </Link>
  );
}
