document.addEventListener('alpine:init', () => {
  const newID = () => {
    const bytes = crypto.getRandomValues(new Uint8Array(16));
    bytes[6] = (bytes[6] & 0x0f) | 0x40;
    bytes[8] = (bytes[8] & 0x3f) | 0x80;
    const hex = Array.from(bytes, byte => byte.toString(16).padStart(2, '0')).join('');
    return `${hex.slice(0, 8)}-${hex.slice(8, 12)}-${hex.slice(12, 16)}-${hex.slice(16, 20)}-${hex.slice(20)}`;
  };

  Alpine.data('gatekeepRules', () => ({
    rules: [],
    examples: [],
    limit: 50,

    init() {
      const { rules, issues, examples, limit } = this.$el.dataset;
      const errors = JSON.parse(issues) || [];
      this.limit = Number(limit);
      this.examples = JSON.parse(examples);
      this.rules = (JSON.parse(rules) || []).map((rule, index) => ({
        ...rule,
        key: newID(),
        issues: errors.filter(issue => issue.RuleNumber === index + 1),
      }));
      this.$watch('rules', () => this.$nextTick(() => this.$dispatch('gatekeep-rules-change')));
    },

    add(example = {}) {
      if (this.rules.length >= this.limit) return;
      const id = newID();
      this.rules.push({ id, key: id, name: example.name || '', enabled: true, expression: example.expression || '', issues: [] });
    },

    move(index, step) {
      const destination = index + step;
      if (destination < 0 || destination >= this.rules.length) return;
      const reordered = this.rules.slice();
      [reordered[index], reordered[destination]] = [reordered[destination], reordered[index]];
      this.rules = reordered;
    },

    serialize() {
      return JSON.stringify(this.rules.map(({ id, name, enabled, expression }) => ({ id, name, enabled, expression })));
    },
  }));
});
