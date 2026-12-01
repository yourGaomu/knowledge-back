import type { ISODate, ISODateTime } from './common';

export type MetadataFieldType = 'keyword' | 'number' | 'date' | 'boolean';

export interface MetadataField {
  key: string;
  label: string;
  type: MetadataFieldType;
  required: boolean;
  filterable: boolean;
  description?: string;
  enum_values?: string[];
  created_at: ISODateTime;
}

export type MetadataFieldInput = Omit<MetadataField, 'created_at'>;

export interface BuiltinMetadataDef {
  key: 'doc_type' | 'source' | 'created_date' | 'effective_date';
  label: string;
  type: MetadataFieldType;
}

export interface MetadataSchema {
  version: number;
  fields: MetadataField[];
  builtin: BuiltinMetadataDef[];
}

export type MetadataValue = string | number | boolean | null;

export interface MetadataFilter {
  key: string;
  op: 'eq' | 'in' | 'range' | 'exists';
  value?: MetadataValue | MetadataValue[];
  gte?: number | ISODate;
  lte?: number | ISODate;
}
