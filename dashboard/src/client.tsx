import { hydrateRoot } from "react-dom/client";
import { App } from "./App";
import type { Snapshot } from "./report";
import "./style.css";
import { useSnapshot } from "./useSnapshot";

function Live({ initial }: { initial: Snapshot }) {
  return <App {...useSnapshot(initial)} />;
}

const root = document.getElementById("root");
const data = document.getElementById("snapshot")?.textContent;
if (root && data) {
  hydrateRoot(root, <Live initial={JSON.parse(data) as Snapshot} />);
}
