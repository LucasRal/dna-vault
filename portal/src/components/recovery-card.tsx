import { CheckCircle2, Hourglass, Loader2, TriangleAlert } from "lucide-react";
import type { ReactNode } from "react";

import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { type DecodeReport, type Package, percent, recoveryView } from "@/lib/packages";

/**
 * The result of the latest recovery. It is the screen for the two endings of
 * the demo:
 *
 *   - at 1% read errors: "Recovered intact", with how many wrong bytes the
 *     codec corrected;
 *   - at 4%: the failure, its reason, and "nothing was delivered".
 *
 * `children` is where the page puts the download. It is rendered for a
 * restored file only. The failed branch has no place for it at all, so a
 * failed recovery cannot show a download whatever the caller passes (rule 5).
 */
export function RecoveryCard({ pkg, children }: { pkg: Package; children?: ReactNode }) {
  const view = recoveryView(pkg);

  switch (view.state) {
    case "none":
      return null;

    case "waiting_for_lab":
      return (
        <Frame icon={<Hourglass aria-hidden className="size-5" />} title="Waiting for the lab to approve reading">
          <p role="status" className="text-muted-foreground">
            Your request is recorded. Nothing is read until the lab operator approves. Nothing for you to do. This
            page updates by itself.
          </p>
        </Frame>
      );

    case "decoding":
      return (
        <Frame icon={<Loader2 aria-hidden className="size-5 animate-spin" />} title="Correcting the lab's read">
          <p role="status" className="text-muted-foreground">
            The lab read the DNA with {percent(view.errorRate)} of its letters misread. The errors are being
            corrected. Nothing for you to do.
          </p>
        </Frame>
      );

    case "restored":
      return (
        <Frame
          icon={<CheckCircle2 aria-hidden className="size-5 text-primary" />}
          title="Recovered intact"
          description="Every reading error was corrected. The file is identical to the one you uploaded."
        >
          <Numbers errorRate={view.errorRate} seed={view.seed} report={view.report} />
          {view.downloadedAt && (
            <p className="text-sm text-muted-foreground">
              Encrypted file fetched to this page at {new Date(view.downloadedAt).toLocaleTimeString("en-GB")}. The
              platform deleted its copy; the DNA stays in the vault.
            </p>
          )}
          {children}
        </Frame>
      );

    case "failed":
      return (
        <Frame
          icon={<TriangleAlert aria-hidden className="size-5 text-destructive" />}
          title="This read failed. Your file is still safe."
        >
          {/* First what the customer needs to know, then the reason, then
              the numbers. */}
          <p>
            <strong>Nothing was delivered.</strong>{" "}
            <span className="text-muted-foreground">
              A file that cannot be fully repaired is never handed over. The DNA in the vault is untouched: you can ask
              again.
            </span>
          </p>
          <Alert variant="destructive">
            <AlertTitle>Why this read failed</AlertTitle>
            <AlertDescription>{view.reason}</AlertDescription>
          </Alert>
          <Numbers errorRate={view.errorRate} seed={view.seed} report={view.report} />
        </Frame>
      );
  }
}

function Frame(props: { icon: ReactNode; title: string; description?: string; children: ReactNode }) {
  return (
    <Card data-testid="recovery-card">
      <CardHeader>
        <CardTitle className="flex items-center gap-2 text-lg">
          {props.icon}
          {props.title}
        </CardTitle>
        {props.description && <CardDescription>{props.description}</CardDescription>}
      </CardHeader>
      <CardContent className="space-y-4">{props.children}</CardContent>
    </Card>
  );
}

/** The three numbers of a decode, large enough to read from the back of a room. */
function Numbers(props: { errorRate: number | null; seed: number | null; report: DecodeReport | null }) {
  const { report } = props;
  const failed = report !== null && report.failed_blocks > 0;
  return (
    <dl className="grid grid-cols-3 gap-3">
      <Figure label="DNA letters misread" testId="error-rate" value={props.errorRate === null ? "—" : percent(props.errorRate)} />
      <Figure
        label="Errors corrected"
        testId="corrected-bytes"
        value={report ? report.corrected_bytes.toLocaleString("en-US") : "—"}
      >
        {failed && "in the parts that could be repaired"}
      </Figure>
      {/* The verdict first, the count under it. */}
      <Figure label="File check" testId="file-check" value={report === null ? "—" : failed ? "Failed" : "Passed"}>
        {report !== null && (
          <span data-testid="blocks">
            {failed
              ? `${report.failed_blocks} of ${report.blocks} parts beyond repair`
              : `${report.blocks} of ${report.blocks} parts repaired`}
          </span>
        )}
      </Figure>
    </dl>
  );
}

function Figure(props: { label: string; value: string; testId: string; children?: ReactNode }) {
  return (
    <div className="rounded-lg border bg-background p-3">
      <dt className="text-xs text-muted-foreground">{props.label}</dt>
      <dd>
        <span data-testid={props.testId} className="text-2xl font-semibold tabular-nums">
          {props.value}
        </span>
        {props.children && <span className="block text-xs text-muted-foreground">{props.children}</span>}
      </dd>
    </div>
  );
}
