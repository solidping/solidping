import { useTranslation } from "react-i18next";
import { ShieldAlert, ShieldCheck } from "lucide-react";
import { Badge } from "@/components/ui/badge";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";

type Output = Record<string, unknown>;

// Google's rules: a listing is worded as uncertain and links to the advisory.
const ADVISORY_URL = "https://docs.cloud.google.com/web-risk/docs/advisory";

const THREAT_KEYS: Record<string, string> = {
  MALWARE: "reputation.threatMalware",
  SOCIAL_ENGINEERING: "reputation.threatPhishing",
  UNWANTED_SOFTWARE: "reputation.threatUnwanted",
};

function asStrings(value: unknown): string[] {
  return Array.isArray(value) ? value.filter((v): v is string => typeof v === "string") : [];
}

// ReputationCard renders a site reputation result: nothing listed, or the threat
// types (with Google's advisory link), or VirusTotal's counts. Returns null
// when the run could not check, so the error stays in the raw output.
export function ReputationCard({ output }: { output: Output | undefined }) {
  const { t } = useTranslation("checks");
  const provider = output?.provider;
  if (!output || typeof provider !== "string" || "error" in output) return null;

  const virusTotal = provider === "virustotal";
  const threats = asStrings(output.threat_types);
  const malicious = typeof output.malicious === "number" ? output.malicious : undefined;
  const suspicious = typeof output.suspicious === "number" ? output.suspicious : 0;
  const total = typeof output.engines_total === "number" ? output.engines_total : 0;
  const reportUrl = typeof output.report_url === "string" ? output.report_url : undefined;
  // VirusTotal without an analysis yet says nothing either way.
  if (virusTotal && malicious === undefined) return null;

  const listed = virusTotal ? (malicious ?? 0) > 0 || suspicious > 0 : threats.length > 0;

  return (
    <Card data-testid="reputation-card">
      <CardHeader>
        <div className="flex flex-wrap items-center gap-2">
          <CardTitle>{t("reputation.title")}</CardTitle>
          {listed ? (
            <Badge variant="destructive" className="gap-1" data-testid="reputation-listed">
              <ShieldAlert className="h-3 w-3" />
              {t("reputation.mayBeUnsafe")}
            </Badge>
          ) : (
            <Badge variant="success" className="gap-1" data-testid="reputation-clean">
              <ShieldCheck className="h-3 w-3" />
              {t("reputation.nothingListed")}
            </Badge>
          )}
        </div>
        <CardDescription>
          {virusTotal ? t("reputation.descriptionVirusTotal") : t("reputation.descriptionGoogle")}
        </CardDescription>
      </CardHeader>
      <CardContent className="space-y-3">
        {!virusTotal && threats.length > 0 && (
          <>
            <div className="flex flex-wrap items-center gap-2">
              {threats.map((threat) => (
                <Badge key={threat} variant="destructive" data-testid={`reputation-threat-${threat}`}>
                  {t(THREAT_KEYS[threat] ?? "reputation.threatOther")}
                </Badge>
              ))}
            </div>
            <p className="text-sm">
              <a
                href={ADVISORY_URL}
                target="_blank"
                rel="noreferrer"
                className="underline"
                data-testid="reputation-advisory-link"
              >
                {t("reputation.advisory")}
              </a>
            </p>
          </>
        )}
        {virusTotal && (
          <p className="text-sm" data-testid="reputation-counts">
            {t("reputation.engines", { malicious, suspicious, total })}
          </p>
        )}
        {virusTotal && reportUrl && (
          <a
            href={reportUrl}
            target="_blank"
            rel="noreferrer"
            className="text-sm underline"
            data-testid="reputation-report-link"
          >
            {t("reputation.report")}
          </a>
        )}
      </CardContent>
    </Card>
  );
}
