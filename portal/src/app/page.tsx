import { PackageList } from "@/components/package-list";
import { SiteHeader } from "@/components/site-header";
import { UploadPanel } from "@/components/upload-panel";

export default function Home() {
  return (
    <div className="flex flex-1 flex-col">
      <SiteHeader />

      <main className="mx-auto grid w-full max-w-5xl flex-1 gap-10 px-6 py-10 lg:grid-cols-[minmax(0,3fr)_minmax(0,2fr)]">
        <div className="space-y-6">
          <div className="space-y-2">
            <h1 className="text-3xl font-semibold tracking-tight">Store a file as DNA</h1>
            <p className="max-w-prose text-muted-foreground">
              Your file is encrypted here, in this browser, with a key that only you keep. What is stored, in
              the vault and on the way to it, is unreadable without that key.
            </p>
          </div>
          <UploadPanel />
        </div>

        <aside className="space-y-6 text-sm lg:pt-24">
          <section className="space-y-3">
            <h2 className="text-base font-medium">Your packages</h2>
            <PackageList />
          </section>
          <section className="space-y-3">
            <h2 className="font-medium">What leaves this browser</h2>
            <ul className="space-y-2">
              <Row sent label="The encrypted bytes" note="Random-looking data, 28 bytes longer than your file." />
              <Row sent label="Their SHA-256 checksum" note="So the platform can check it received them intact." />
              <Row
                sent
                label="The file name"
                note="Sent as it is, to show in your list. Rename the file first if its name says too much."
              />
              <Row label="The key" note="Never. It is written to your key file and nowhere else." />
              <Row label="The file in the clear" note="Never. It is read and encrypted in this page." />
            </ul>
          </section>
          <section className="space-y-2 rounded-lg border bg-card p-4">
            <h2 className="font-medium">How the encryption works</h2>
            <p className="text-muted-foreground">
              AES-GCM with a new 256-bit key for each file. It hides the content and also seals it: if a single
              bit changes on the way back, decryption fails and you get an error, never a damaged file.
            </p>
          </section>
        </aside>
      </main>
    </div>
  );
}

function Row(props: { sent?: boolean; label: string; note: string }) {
  return (
    <li className="grid grid-cols-[4.5rem_1fr] gap-x-3">
      <span
        className={
          "h-fit rounded-md px-2 py-0.5 text-center text-xs font-medium " +
          (props.sent ? "bg-secondary text-secondary-foreground" : "bg-primary text-primary-foreground")
        }
      >
        {props.sent ? "Sent" : "Stays"}
      </span>
      <span>
        <span className="font-medium">{props.label}.</span>{" "}
        <span className="text-muted-foreground">{props.note}</span>
      </span>
    </li>
  );
}
