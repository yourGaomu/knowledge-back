export type LegacyStatus = 'queued' | 'processing' | 'prepared' | 'failed';

export interface LegacyVersion {
  id: string;
  document_id: string;
  space_id: string;
  version: number;
  filename: string;
  sha256: string;
  status: LegacyStatus;
  attempt: number;
  error?: string;
  created_at: string;
}

export interface LegacySource {
  page?: number;
  heading?: string;
  line?: number;
  sheet?: string;
  row?: number;
}

export interface LegacyChunk {
  ordinal: number;
  text: string;
  source: LegacySource;
}
