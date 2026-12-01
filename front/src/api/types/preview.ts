import type { Locator } from './chunk';
import type { ID } from './common';
import type { FileFormat } from './document';

export type IrBlock =
  | { ordinal: number; type: 'heading'; level: number; text: string; path: string[]; locator?: Locator }
  | { ordinal: number; type: 'paragraph'; text: string; locator?: Locator }
  | {
      ordinal: number;
      type: 'table';
      headers: string[];
      rows: string[][];
      caption?: string;
      locator?: Locator;
    }
  | { ordinal: number; type: 'code'; language?: string; text: string; locator?: Locator }
  | {
      ordinal: number;
      type: 'image';
      alt?: string;
      ocr_text?: string;
      image_url?: string;
      locator?: Locator;
    };

export interface IrPage {
  version_id: ID;
  format: FileFormat;
  location_precision: 'page' | 'sheet_row' | 'slide' | 'heading' | 'line' | 'none';
  blocks: IrBlock[];
  next_from: number | null;
  sheets?: string[];
}
