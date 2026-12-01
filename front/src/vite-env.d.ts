/// <reference types="vite/client" />

interface ImportMetaEnv {
  readonly VITE_API_MODE?: string;
  readonly VITE_DEV_SPACE_ID?: string;
  readonly VITE_DEV_KB_ID?: string;
  readonly VITE_MCP_PUBLIC_URL?: string;
}

interface ImportMeta {
  readonly env: ImportMetaEnv;
}
