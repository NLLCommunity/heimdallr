document.addEventListener('alpine:init', () => {
  Alpine.data('gatekeepRules', () => ({
    rules: [],
    nextKey: 0,
    maxRules: 0,
    template: '',
    templateName: '',
    inputLabel: '',
    numeric: false,
    argument: '',

    init() {
      this.rules = JSON.parse(this.$el.dataset.rules).map(rule => ({ ...rule, key: this.nextKey++ }));
      this.maxRules = Number(this.$el.dataset.maxRules);
      this.selectTemplate(this.$refs.templates.selectedOptions[0]);
    },

    selectTemplate(option) {
      this.template = option.dataset.expression;
      this.templateName = option.value;
      this.inputLabel = option.dataset.label;
      this.numeric = option.dataset.numeric === 'true';
      this.argument = option.dataset.default;
    },

    atRuleLimit() {
      return this.rules.length >= this.maxRules;
    },

    validArgument() {
      if (!this.inputLabel) return true;
      const value = String(this.argument).trim();
      return value !== '' && (!this.numeric || (Number.isFinite(Number(value)) && Number(value) >= 0));
    },

    addRule(name = '', expression = '') {
      if (this.atRuleLimit()) return;
      this.rules.push({ key: this.nextKey++, name, expression, enabled: true });
    },

    insertTemplate() {
      if (!this.validArgument()) return;
      const argument = this.numeric ? Number(this.argument) : String(this.argument);
      const expression = this.template.replace('{{value}}', () => JSON.stringify(argument));
      this.addRule(this.templateName, expression);
    },

    serializeRules() {
      return JSON.stringify(this.rules.map(({ name, expression, enabled }) => ({ name, expression, enabled })));
    },
  }));
});
