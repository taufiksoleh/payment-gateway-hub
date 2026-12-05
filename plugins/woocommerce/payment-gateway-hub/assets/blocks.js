/* Block checkout integration: a channel picker whose choice is sent as the
 * payment data "hub_channel". Plain script, no build step. */
(function () {
  var registry = window.wc && window.wc.wcBlocksRegistry;
  var settings = window.wc && window.wc.wcSettings;
  if (!registry || !settings) {
    return;
  }
  var el = window.wp.element;
  var h = el.createElement;
  var decode = window.wp.htmlEntities.decodeEntities;
  var data = settings.getSetting('payment_gateway_hub_data', {});
  var title = decode(data.title || 'Payment Gateway Hub');
  var channels = data.channels || [];

  function Content(props) {
    var state = el.useState(channels.length ? channels[0].value : '');
    var channel = state[0];
    var setChannel = state[1];
    var onPaymentSetup = props.eventRegistration.onPaymentSetup;
    var types = props.emitResponse.responseTypes;

    el.useEffect(function () {
      return onPaymentSetup(function () {
        if (!channel) {
          return { type: types.ERROR, message: 'Choose a payment method.' };
        }
        return { type: types.SUCCESS, meta: { paymentMethodData: { hub_channel: channel } } };
      });
    }, [onPaymentSetup, channel, types]);

    return h(
      'div',
      null,
      data.description ? h('p', null, decode(data.description)) : null,
      h(
        'select',
        {
          value: channel,
          'aria-label': 'Payment method',
          onChange: function (e) { setChannel(e.target.value); },
        },
        channels.map(function (c) { return h('option', { key: c.value, value: c.value }, c.label); })
      )
    );
  }

  registry.registerPaymentMethod({
    name: 'payment_gateway_hub',
    label: h('span', null, title),
    ariaLabel: title,
    content: h(Content),
    edit: h(Content),
    canMakePayment: function () { return channels.length > 0; },
    supports: { features: data.supports || ['products'] },
  });
})();
