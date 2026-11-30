import { describe, expect, it } from 'vitest';
import { modelPickerOptions, poolModelIds, poolUnavailableReason, toggleModelSelection } from './modelPickerOptions';
import type { ConfiguredModel, Credential, Model } from './types';

const claude: ConfiguredModel = { id: 'claude-default', name: 'Claude', provider: 'claude', model: 'claude-sonnet-5', enabled: true };
const openai: Model = { provider: 'openai', id: 'gpt-5.6-terra', displayName: 'GPT-5.6 Terra', supportsTools: true, supportsImages: true, supportsReasoning: true, inputPerMTok: 0, cachedInputPerMTok: 0, outputPerMTok: 0, hidden: false, source: 'bundled' };
const key = (provider: string, enabled = true): Credential => ({ id: 'credential', provider, kind: 'api_key', label: 'key', last4: '1234', enabled, isDefault: true, fallback: false, createdAt: '' });

describe('connected-provider model picker', () => {
  it('shows connected ChatGPT catalog models without requiring Settings → Models', () => {
    const result = modelPickerOptions([openai], [claude], [key('openai')]);
    expect(result).toEqual([expect.objectContaining({ provider: 'openai', model: 'gpt-5.6-terra', id: 'catalog:openai/gpt-5.6-terra' })]);
  });

  it('hides disconnected providers and responds to disabled credentials', () => {
    expect(modelPickerOptions([openai], [claude], [key('openai', false)])).toEqual([]);
    expect(modelPickerOptions([openai], [claude], [key('claude')])).toEqual([claude]);
  });

  it('does not duplicate configured models or resurrect explicitly disabled models', () => {
    const configured = [{ ...claude, provider: 'openai', model: openai.id, id: 'saved' }];
    expect(modelPickerOptions([openai], configured, [key('openai')])).toEqual(configured);
    expect(modelPickerOptions([openai], [{ ...configured[0], enabled: false }], [key('openai')])).toEqual([]);
  });

  it('excludes hidden and non-chat/tool catalog choices', () => {
    expect(modelPickerOptions([{ ...openai, hidden: true }, { ...openai, id: 'embedding', supportsTools: false }], [], [key('openai')])).toEqual([]);
  });

  it('creates stable pool memberships from choices and preserves existing model IDs', () => {
    const draft = [claude];
    const choices = modelPickerOptions([openai], [claude], [key('claude'), key('openai')]);
    const result = poolModelIds(draft, choices, () => 'new-model');
    expect(result).toEqual(['claude-default', 'new-model']);
    expect(draft).toHaveLength(2);
    expect(draft[1]).toEqual(expect.objectContaining({ provider: 'openai', model: openai.id, id: 'new-model' }));
    expect(poolModelIds(draft, choices, () => 'unused')).toEqual(result);
    expect(draft).toHaveLength(2);
  });
});

// Catches credential-gating local chat models and mixing them into cloud pools.
describe('Local Workbench model choices', () => {
  const local: Model = { ...openai, provider: 'workbench_local', id: 'promotion', displayName: 'Tiny · Local', supportsTools: false, supportsImages: false, supportsReasoning: false, source: 'workbench' };
  it('shows promoted chat-only checkpoints without a credential', () => {
    expect(modelPickerOptions([local], [], [])).toEqual([expect.objectContaining({ provider: 'workbench_local', model: 'promotion', name: 'Tiny · Local' })]);
    expect(modelPickerOptions([{ ...local, hidden: true }], [], [])).toEqual([]);
    expect(modelPickerOptions([], [{ id: 'old', provider: 'workbench_local', model: 'removed', name: 'Removed', enabled: true }], [])).toEqual([]);
  });
  it('selects local exclusively and replaces local when choosing a cloud model', () => {
    const choices = modelPickerOptions([local, openai], [claude], [key('claude'), key('openai')]);
    const localChoice = choices.find(m => m.provider === 'workbench_local')!;
    expect(toggleModelSelection(['claude-default'], localChoice, choices)).toEqual([localChoice.id]);
    expect(toggleModelSelection([localChoice.id], claude, choices)).toEqual(['claude-default']);
    expect(toggleModelSelection([localChoice.id], localChoice, choices)).toEqual([]);
    expect(toggleModelSelection(['claude-default'], choices.find(m => m.provider === 'openai')!, choices)).toEqual(['claude-default', 'catalog:openai/gpt-5.6-terra']);
  });
});

it('explains unavailable pool members and allows a connected fallback', () => {
  const backup = { ...claude, id: 'backup', provider: 'openai' };
  const pool = { id: 'p', name: 'Coding', strategy: 'priority' as const, enabled: true, models: [claude.id, backup.id] };
  expect(poolUnavailableReason(pool, [claude, backup], [])).toMatch(/Connect a pool provider/);
  expect(poolUnavailableReason(pool, [claude, backup], [backup])).toBe('');
  expect(poolUnavailableReason(pool, [{ ...claude, enabled: false }], [])).toMatch(/Enable a model/);
  expect(poolUnavailableReason(pool, [claude, { ...backup, provider: 'workbench_local' }], [claude])).toMatch(/individually/);
});
