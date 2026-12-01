import type { Locator } from './chunk';
import type { ID, ISODateTime } from './common';
import type { GraphStatus } from './document';

export interface EntityRef {
  id: ID;
  name: string;
  type: string;
}

export interface Entity extends EntityRef {
  kb_id: ID;
  normalized_name: string;
  aliases: string[];
  degree: number;
  evidence_count: number;
  is_hub: boolean;
  updated_at: ISODateTime;
}

export interface Relation {
  id: ID;
  source: EntityRef;
  target: EntityRef;
  type: string;
  evidence_count: number;
  confidence?: number | null;
}

export interface Evidence {
  chunk_id: ID;
  document_id: ID;
  version_id: ID;
  document_title: string;
  text: string;
  span?: [number, number] | null;
  locator: Locator;
  extractor: { kind: 'llm' | 'rule'; model_id?: string; prompt_version?: string };
  valid: boolean;
}

export interface EntityDetail extends Entity {
  evidence: Evidence[];
  top_relations: Relation[];
}

export interface RelationDetail extends Relation {
  evidence: Evidence[];
}

export interface GraphStats {
  entities: number;
  relations: number;
  documents: {
    ready: number;
    pending: number;
    running: number;
    failed: number;
    budget_exceeded: number;
    disabled: number;
  };
  budget: {
    used_tokens_today: number;
    tokens_per_day: number;
    status: 'ok' | 'throttled' | 'exceeded';
  };
  dictionary: {
    generation: number;
    loaded_at?: ISODateTime | null;
  };
}

export interface DocumentGraph {
  version_id: ID | null;
  graph_status: GraphStatus;
  entities: Array<Entity & { evidence_in_document: number }>;
  relations_count: number;
}
