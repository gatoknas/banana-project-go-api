-- =============================================================================
-- Ayurami POS - Initial Catalog Seed Script
-- Includes:
--   1. Categories (9 records) & Units of Measure (11 records)
--   2. Suppliers (16 records)
--   3. Products (15 records, initialized with average_cost = 0.00)
--   4. Inventories (15 records, initialized with current_stock = 0.0000)
-- Note: Initial user accounts are managed at runtime (seedDefaultAdmin / API)
--       and are intentionally excluded from version control.
-- Safe & Idempotent (uses ON CONFLICT + synchronizes SERIAL sequences)
-- =============================================================================

BEGIN;

-- =============================================================================
-- 1. CATEGORIES & UNITS OF MEASURE
-- =============================================================================
INSERT INTO public.categories (id, name, created_at) VALUES
    (1, 'Pasabocas y Golosinas', '2026-09-18 21:15:43.644841+00'),
    (2, 'Frutas',                '2026-09-18 21:15:43.644841+00'),
    (3, 'Helados',               '2026-09-18 21:15:43.644841+00'),
    (4, 'Jugos Naturales',       '2026-09-18 21:15:43.644841+00'),
    (5, 'Bebidas',               '2026-09-18 21:15:43.644841+00'),
    (6, 'Sanduches',             '2026-09-18 21:15:43.644841+00'),
    (7, 'Adiciones',             '2026-09-18 21:15:43.644841+00'),
    (8, 'Desechables',           '2026-09-18 21:15:43.644841+00'),
    (9, 'Cafeteria',             '2026-09-21 23:32:45.461263+00')
ON CONFLICT (id) DO UPDATE
SET name = EXCLUDED.name;

INSERT INTO public.units_of_measure (id, name, abbreviation, created_at) VALUES
    (1,  'Unidad',    'und', '2026-09-18 21:15:43.646348+00'),
    (2,  'Caja',      'cj',  '2026-09-18 21:15:43.646348+00'),
    (3,  'Kilo',      'kg',  '2026-09-18 21:15:43.646348+00'),
    (4,  'Jarra',     'jr',  '2026-09-18 21:15:43.646348+00'),
    (5,  'Vaso',      'vs',  '2026-09-18 21:15:43.646348+00'),
    (6,  'Libra',     'lb',  '2026-09-18 21:15:43.646348+00'),
    (7,  'Bulto',     'bl',  '2026-09-18 21:15:43.646348+00'),
    (8,  'Paquete',   'paq', '2026-09-18 21:15:43.646348+00'),
    (9,  'Gramo',     'g',   '2026-09-24 23:01:03.117492+00'),
    (10, 'Mililitro', 'ml',  '2026-09-24 23:01:03.117492+00'),
    (11, 'Litro',     'lt',  '2026-09-24 23:01:03.117492+00')
ON CONFLICT (id) DO UPDATE
SET name = EXCLUDED.name,
    abbreviation = EXCLUDED.abbreviation;

-- =============================================================================
-- 2. SUPPLIERS (16 records)
-- =============================================================================
INSERT INTO public.suppliers (id, tax_id, company_name, contact_name, phone, email, created_at, description, address) VALUES
    (1,  '1',             'Victor Plaza Naranja',                      'Victor Plaza Naranja', '1',                  NULL, '2026-09-25 00:46:49.136966+00', 'Naranja', NULL),
    (2,  '15336927',      'Frutas L&C',                                NULL,                   '9999999999',         NULL, '2026-09-30 01:33:31.328118+00', 'Mango por cajas', NULL),
    (3,  '900.294.901-7', 'SERKA ARARY SAS',                           NULL,                   '6045400030 ext 206', NULL, '2026-09-30 01:39:40.82897+00',  'Desechables', NULL),
    (4,  '1039449837-9',  'Andres Naranjo Restrepo Bodega Rosales',    NULL,                   '2855878',            NULL, '2026-09-30 01:42:05.1906+00',   'gaseosas', NULL),
    (5,  '902004611-0',   'Comercializadora de refrigerados nutresa',  NULL,                   '3614230',            NULL, '2026-09-30 01:45:04.405233+00', E'carnes\nres\ncerdo', NULL),
    (6,  '901.262.666',   'andina comercio de antioquia sas',          NULL,                   '5609050 - 3618675',  NULL, '2026-09-30 01:48:41.880611+00', E'mercado\nmiel\ncafe\nlavaplatos', NULL),
    (8,  '901.246.091-5', 'vergreen sas',                              NULL,                   '3148945870',         NULL, '2026-09-30 01:53:11.12907+00',  'banano', NULL),
    (9,  '890.201.881-4', 'AVSA SA',                                   NULL,                   '6044031091',         NULL, '2026-09-30 01:59:42.139083+00', E'pollo\npechuga', NULL),
    (10, '900.294.901',   'salsas y confites ARARY SAS',               NULL,                   '5400030',            NULL, '2026-09-30 02:03:12.603285+00', E'galleta corazon\nleche condensada\nmayonesa', NULL),
    (11, NULL,            'fruto sami',                                NULL,                   '3243308759',         NULL, '2026-09-30 02:06:28.170063+00', 'pulpa', NULL),
    (12, NULL,            'la coste - frutos importados y nacionales', 'yudys arroyo',         '3104021162',         NULL, '2026-09-30 02:09:03.321754+00', E'mango\nmelon\nkiwi\nmanzana', NULL),
    (13, NULL,            'confiteria cokonu',                         NULL,                   '3053624422',         NULL, '2026-09-30 02:11:25.423854+00', E'confite tamarindo\ngalleta punto', NULL),
    (14, '986.368.35-1',  'fision frutal',                             NULL,                   '3052456527',         NULL, '2026-09-30 02:13:14.48459+00',  'piña oro', NULL),
    (15, '900.503.970-3', 'luis londoño frutos secos',                 NULL,                   '3012125951',         NULL, '2026-09-30 02:15:00.61245+00',  E'barra riberplus\nturron magico', NULL),
    (16, '221.310.74-7',  'distribuidora maracuyeah',                  NULL,                   '3137954906',         NULL, '2026-09-30 02:16:46.642154+00', 'maracuya', NULL),
    (17, '900.829.065-2', 'comercializador diego duque',               NULL,                   '6042851926',         NULL, '2026-09-30 02:18:17.195576+00', 'guanabana', NULL)
ON CONFLICT (id) DO UPDATE
SET tax_id       = EXCLUDED.tax_id,
    company_name = EXCLUDED.company_name,
    contact_name = EXCLUDED.contact_name,
    phone        = EXCLUDED.phone,
    email        = EXCLUDED.email,
    description  = EXCLUDED.description,
    address      = EXCLUDED.address;

-- =============================================================================
-- 3. PRODUCTS (15 records, initialized with average_cost = 0.00)
-- =============================================================================
INSERT INTO public.products (id, name, description, category_id, unit_of_measure_id, sell_price, average_cost, is_for_sale, requires_recipe, created_at, updated_at) VALUES
    (1,  'Sanduche Pollo',                     'Sanduche de pollo',                                  6, 1, 17000.00, 0.00, true, false, '2026-09-21 22:54:28.854446+00', '2026-09-24 22:03:53.140989+00'),
    (2,  'Sanduche Ranchero',                  'Sanduche de salchicha ranchera',                     6, 1, 17000.00, 0.00, true, false, '2026-09-21 22:55:07.843997+00', '2026-09-24 22:04:11.671548+00'),
    (3,  'Sanduche Mixto',                     'Sanduche con pollo desmechado y salchicha ranchera', 6, 1, 17000.00, 0.00, true, false, '2026-09-21 22:55:38.143504+00', '2026-09-24 22:04:01.698062+00'),
    (4,  'Cafe 500 gr',                        'Cafe de origen de 500 gr',                           9, 1, 45000.00, 0.00, true, false, '2026-09-21 23:43:35.244348+00', '2026-09-21 23:43:35.244348+00'),
    (5,  'Cafe 250 gr',                        'Cafe de 250 gr',                                     9, 1, 25000.00, 0.00, true, false, '2026-09-21 23:44:18.795076+00', '2026-09-21 23:44:18.795076+00'),
    (6,  'Sanduche Jamon y Queso',             'sanduche jamon y queso',                             6, 1, 17000.00, 0.00, true, false, '2026-09-24 22:04:52.132577+00', '2026-09-24 22:04:52.132577+00'),
    (7,  'Salpicon 12 Oz',                     'salpicon solo 12 Oz (pequeño)',                      2, 1,  5000.00, 0.00, true, false, '2026-09-24 22:06:47.835979+00', '2026-09-24 22:06:47.835979+00'),
    (8,  'Salpicon 16 Oz',                     'salpicon solo grande 16 Oz',                         2, 1,  7000.00, 0.00, true, false, '2026-09-24 22:07:17.65376+00',  '2026-09-24 22:07:17.65376+00'),
    (9,  'Salpicon con helado 14 Oz',          'Salpicon con helado 14 Oz ',                         2, 1, 12000.00, 0.00, true, false, '2026-09-24 22:08:01.341117+00', '2026-09-24 22:08:01.341117+00'),
    (10, 'Salpicon con queso y helado 16 Oz',  'Salpicon con queso y helado 16 Oz',                  2, 1, 15000.00, 0.00, true, false, '2026-09-24 22:08:37.725018+00', '2026-09-24 22:08:37.725018+00'),
    (11, 'Jugo Naranja pequeño (9 Oz)',        'Jugo Naranja 9 Oz pequeño',                          4, 1,  4500.00, 0.00, true, false, '2026-09-24 22:10:11.945041+00', '2026-10-02 21:40:07.033842+00'),
    (12, 'Jugo de Naranja grande (14 Oz)',     'Jugo de Naranja 14 Oz mediano',                      4, 1,  6000.00, 0.00, true, false, '2026-09-24 22:10:41.716664+00', '2026-10-02 21:40:41.201151+00'),
    (13, 'Jugo de naranja en Jarra (1 litro)', 'Jugo de naranja Jarra 1 litro',                      4, 1, 12000.00, 0.00, true, false, '2026-09-24 22:11:12.873672+00', '2026-10-02 21:40:25.313122+00'),
    (14, 'Naranja',                            'Naranja Valencia',                                   2, 1,  2100.00, 0.00, true, false, '2026-09-25 00:45:42.669734+00', '2026-09-25 00:50:22.556732+00'),
    (15, 'Banano',                             'Banano',                                             2, 1,  1000.00, 0.00, true, false, '2026-09-25 17:19:21.079542+00', '2026-10-02 21:45:04.411097+00')
ON CONFLICT (id) DO UPDATE
SET name               = EXCLUDED.name,
    description        = EXCLUDED.description,
    category_id        = EXCLUDED.category_id,
    unit_of_measure_id = EXCLUDED.unit_of_measure_id,
    sell_price         = EXCLUDED.sell_price,
    is_for_sale        = EXCLUDED.is_for_sale,
    requires_recipe    = EXCLUDED.requires_recipe;

-- =============================================================================
-- 4. INVENTORIES (15 records, initialized with clean 0.0000 stock)
-- =============================================================================
INSERT INTO public.inventories (product_id, current_stock, minimum_stock, maximum_stock)
SELECT id, 0.0000, 0.0000, 0.0000
FROM public.products
ON CONFLICT (product_id) DO NOTHING;

-- =============================================================================
-- 5. SYNCHRONIZE SERIAL SEQUENCES
-- =============================================================================
SELECT pg_catalog.setval('public.categories_id_seq',       (SELECT COALESCE(MAX(id), 1) FROM public.categories),       true);
SELECT pg_catalog.setval('public.units_of_measure_id_seq', (SELECT COALESCE(MAX(id), 1) FROM public.units_of_measure), true);
SELECT pg_catalog.setval('public.suppliers_id_seq',        (SELECT COALESCE(MAX(id), 1) FROM public.suppliers),        true);
SELECT pg_catalog.setval('public.products_id_seq',         (SELECT COALESCE(MAX(id), 1) FROM public.products),         true);

COMMIT;
