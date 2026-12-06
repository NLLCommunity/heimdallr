document.addEventListener('alpine:init', () => {
  Alpine.data('gatekeepRules', () => ({
    rules: [],
    nextKey: 0,
    maxRules: 0,

    init() {
      this.rules = JSON.parse(this.$el.dataset.rules).map(rule => ({ ...rule, key: this.nextKey++ }));
      this.maxRules = Number(this.$el.dataset.maxRules);
    },

    atRuleLimit() {
      return this.rules.length >= this.maxRules;
    },

    addRule(name = '', expression = '') {
      if (this.atRuleLimit()) return;
      this.rules.push({ key: this.nextKey++, name, expression, enabled: true });
    },

    insertTemplate() {
      const option = this.$refs.templates.selectedOptions[0];
      this.addRule(option.value, option.dataset.expression);
    },

    serializeRules() {
      return JSON.stringify(this.rules.map(({ name, expression, enabled }) => ({ name, expression, enabled })));
    },
  }));
});
