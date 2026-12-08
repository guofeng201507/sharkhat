import { t } from "@/i18n";

import packageJson from "../../package.json";

const currentYear = new Date().getFullYear();

export const APP_CONFIG = {
  name: "SharkHat",
  version: packageJson.version,
  copyright: `© ${currentYear}, SharkHat.`,
  meta: {
    title: t("SharkHat — Autonomous Penetration Testing Console"),
    description: t("Console for the LLM-driven autonomous penetration testing system"),
  },
};
